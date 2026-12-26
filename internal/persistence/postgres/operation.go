package postgres

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

const (
	t1CommandScope                = "T1_OPERATION_CREATE"
	t1ReconciliationBudgetMaximum = uint64(3)
	supportedStoreSchemaVersion   = int64(3)
	t1MaxSerializationAttempts    = 16
)

var (
	// ErrOperationConflict reports an operation ID reused with a different
	// identity or initial lease.
	ErrOperationConflict = errors.New("postgres: operation identity conflict")
	// ErrStoreHalted reports a halted or non-active store. No mutation occurs.
	ErrStoreHalted = errors.New("postgres: store is halted or unhealthy")
	// ErrUnsupportedSchema reports an unsupported store schema version.
	ErrUnsupportedSchema = errors.New("postgres: unsupported store schema version")
)

func corruptf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptStore, fmt.Sprintf(format, args...))
}

// CreateOperationRequest is the T1 operation-creation request. TransactionID
// is optional transaction metadata; when empty a deterministic command
// metadata ID is derived from the operation ID. The protocol idempotency key
// is always operation ID.
type CreateOperationRequest struct {
	Identity      protocol.OperationIdentity
	Lease         protocol.Lease
	TransactionID string
}

func (r CreateOperationRequest) validate() error {
	if err := r.Identity.Validate(); err != nil {
		return err
	}
	if err := r.Lease.Validate(); err != nil {
		return err
	}
	if r.Identity.FencingGeneration == 0 {
		return protocol.ErrStaleFencing
	}
	if r.TransactionID != "" && strings.TrimSpace(r.TransactionID) == "" {
		return fmt.Errorf("postgres: T1 transaction ID cannot be whitespace-only")
	}
	return nil
}

func (r CreateOperationRequest) payloadDigest() string {
	return creationPayloadDigest(r.Identity, r.Lease)
}

// effectiveTransactionID uses the caller-supplied transaction metadata when
// present, otherwise a deterministic command metadata ID. The protocol
// idempotency key remains operation ID.
func (r CreateOperationRequest) effectiveTransactionID() string {
	if r.TransactionID != "" {
		return r.TransactionID
	}
	return t1CommandScope + ":" + r.Identity.OperationID
}

func classifyResolutionReadError(err error) CommitOutcome {
	if err == nil {
		return Unknown
	}
	if errors.Is(err, ErrCorruptStore) {
		return CorruptInconsistent
	}
	state := sqlStateOf(err)
	if strings.HasPrefix(state, "22") || strings.HasPrefix(state, "42") || state == "XX000" {
		return CorruptInconsistent
	}
	return Unknown
}

// evaluateT1ExistingCreation evaluates an existing creation set against a
// request in a fail-closed way. It returns COMMITTED replay for an exact
// duplicate, NOT_COMMITTED/ErrOperationConflict for a different identity/lease,
// and CORRUPT_INCONSISTENT for incoherent stored rows.
func evaluateT1ExistingCreation(req CreateOperationRequest, payloadDigest string, idem idempotencyRecord, creation OperationCreationRecords) (CreateOperationResult, CommitOutcome, error) {
	operationID := req.Identity.OperationID
	switch idem.Outcome {
	case string(Committed), string(Unknown):
		if !idempotencyMatchesCreation(idem, operationID, creation) {
			return CreateOperationResult{}, CorruptInconsistent, corruptf("idempotency outcome references mismatch creation set for %s", operationID)
		}
	case string(NotCommitted):
		return CreateOperationResult{}, CorruptInconsistent, corruptf("NOT_COMMITTED idempotency outcome with creation set for %s", operationID)
	default:
		return CreateOperationResult{}, CorruptInconsistent, corruptf("invalid persisted idempotency outcome %q for %s", idem.Outcome, operationID)
	}
	if idem.PayloadDigest != payloadDigest {
		if creation.Identity == req.Identity && creation.Lease == req.Lease {
			return CreateOperationResult{}, CorruptInconsistent, corruptf("idempotency payload mismatch for matching operation %s", operationID)
		}
		return CreateOperationResult{}, NotCommitted, fmt.Errorf("%w: operation ID %s exists with different identity/lease", ErrOperationConflict, operationID)
	}
	if creation.Identity != req.Identity || creation.Lease != req.Lease {
		return CreateOperationResult{}, CorruptInconsistent, corruptf("idempotency payload matches but creation identity/lease differs for %s", operationID)
	}
	return CreateOperationResult{
		Outcome:  Committed,
		Record:   creation.Intent,
		Replayed: true,
	}, Committed, nil
}

func evaluateT1IdempotencyWithoutCreation(req CreateOperationRequest, payloadDigest string, idem idempotencyRecord) (CreateOperationResult, CommitOutcome, error) {
	operationID := req.Identity.OperationID
	switch idem.Outcome {
	case string(Committed):
		return CreateOperationResult{}, CorruptInconsistent, corruptf("committed idempotency outcome without creation set for %s", operationID)
	case string(Unknown):
		if idem.PayloadDigest == payloadDigest {
			return CreateOperationResult{}, Unknown, fmt.Errorf("postgres: unresolved idempotency outcome for %s", operationID)
		}
		return CreateOperationResult{}, CorruptInconsistent, corruptf("unresolved idempotency outcome payload mismatch without creation set for %s", operationID)
	case string(NotCommitted):
		if idem.PayloadDigest != payloadDigest {
			return CreateOperationResult{}, NotCommitted, fmt.Errorf("%w: idempotency payload mismatch for operation %s", ErrOperationConflict, operationID)
		}
		return CreateOperationResult{Outcome: NotCommitted}, NotCommitted, nil
	default:
		return CreateOperationResult{}, CorruptInconsistent, corruptf("invalid persisted idempotency outcome %q for %s", idem.Outcome, operationID)
	}
}

// CreateOperationResult carries the T1 outcome and, when committed, the
// committed INTENT_DURABLE canonical record.
type CreateOperationResult struct {
	Outcome  CommitOutcome
	Record   protocol.Record
	Replayed bool
}

// OperationCreationRecords is a verified view of an operation's authoritative
// creation set read back from PostgreSQL.
type OperationCreationRecords struct {
	OperationID string
	Identity    protocol.OperationIdentity
	Lease       protocol.Lease
	Prepared    protocol.Record
	Intent      protocol.Record
	Latest      protocol.Record
	Records     []protocol.Record
}

type t1Executor struct {
	commit       func(*sql.Tx) error
	beforeCommit func(*sql.Tx) error
}

var defaultT1Executor = t1Executor{
	commit: func(tx *sql.Tx) error { return tx.Commit() },
}

// CreateOperation executes T1 exactly: validation, preconditions, global
// sequence capacity, two consecutive canonical records PREPARED and
// INTENT_DURABLE, operation authority/projection, allocator/tip, and
// idempotency outcome in one atomic serializable PostgreSQL transaction.
func CreateOperation(ctx context.Context, db *sql.DB, req CreateOperationRequest) (CreateOperationResult, error) {
	if err := req.validate(); err != nil {
		return CreateOperationResult{Outcome: NotCommitted}, err
	}
	return createOperationWithExecutor(ctx, db, req, defaultT1Executor)
}

func createOperationWithExecutor(ctx context.Context, db *sql.DB, req CreateOperationRequest, exec t1Executor) (CreateOperationResult, error) {
	if err := req.validate(); err != nil {
		return CreateOperationResult{Outcome: NotCommitted}, err
	}
	if exec.commit == nil {
		exec.commit = defaultT1Executor.commit
	}
	payloadDigest := req.payloadDigest()
	var lastErr error
	for attempt := 0; attempt < t1MaxSerializationAttempts; attempt++ {
		result, outcome, err, retry := createOperationOnce(ctx, db, req, payloadDigest, exec)
		result.Outcome = outcome
		if retry {
			lastErr = err
			continue
		}
		if outcome == NotCommitted && sqlStateOf(err) == "23505" {
			resolved, resolveErr := ResolveCreateOperation(ctx, db, req)
			switch resolved.Outcome {
			case Committed:
				resolved.Replayed = true
				return resolved, resolveErr
			case Unknown, CorruptInconsistent:
				if resolveErr != nil {
					return resolved, resolveErr
				}
				return resolved, err
			default:
				if resolveErr != nil {
					return resolved, resolveErr
				}
				return CreateOperationResult{Outcome: NotCommitted}, err
			}
		}
		return result, err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("postgres: T1 serialization attempts exhausted")
	}
	return CreateOperationResult{Outcome: NotCommitted}, fmt.Errorf("postgres: T1 serialization retries exhausted: %w", lastErr)
}

func createOperationOnce(ctx context.Context, db *sql.DB, req CreateOperationRequest, payloadDigest string, exec t1Executor) (CreateOperationResult, CommitOutcome, error, bool) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: false})
	if err != nil {
		return CreateOperationResult{}, Unknown, fmt.Errorf("postgres: begin T1 transaction: %w", err), false
	}
	finished := false
	defer func() {
		if !finished {
			_ = tx.Rollback()
		}
	}()

	abort := func(cause error, outcome CommitOutcome) (CreateOperationResult, CommitOutcome, error, bool) {
		rbErr := tx.Rollback()
		finished = true
		if rbErr != nil {
			return CreateOperationResult{}, Unknown, fmt.Errorf("postgres: T1 rollback indeterminate: cause=%v rollback=%v", cause, rbErr), false
		}
		if outcome == NotCommitted {
			state := sqlStateOf(cause)
			retry := state == "40001" || state == "40P01"
			return CreateOperationResult{}, outcome, cause, retry
		}
		return CreateOperationResult{}, outcome, cause, false
	}

	store, err := loadStoreState(ctx, tx, true)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if store.schemaVersion != supportedStoreSchemaVersion {
		return abort(fmt.Errorf("%w: %d", ErrUnsupportedSchema, store.schemaVersion), NotCommitted)
	}
	if store.halted {
		return abort(ErrStoreHalted, NotCommitted)
	}
	allocator, err := loadAllocatorState(ctx, tx, true)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}

	commandKey := req.Identity.OperationID
	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t1CommandScope, commandKey)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	_, authFound, err := loadOperationAuthority(ctx, tx, commandKey)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	creation, creationFound, err := readCreationSet(ctx, tx, commandKey)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if authFound != creationFound {
		return abort(corruptf("operation authority and creation-set presence disagree for %s", commandKey), CorruptInconsistent)
	}

	if idemFound {
		var (
			result  CreateOperationResult
			outcome CommitOutcome
			evalErr error
		)
		if creationFound {
			result, outcome, evalErr = evaluateT1ExistingCreation(req, payloadDigest, idem, creation)
		} else {
			result, outcome, evalErr = evaluateT1IdempotencyWithoutCreation(req, payloadDigest, idem)
		}
		if outcome == Committed || (outcome == NotCommitted && evalErr == nil) {
			_ = tx.Rollback()
			finished = true
			result.Outcome = outcome
			return result, outcome, nil, false
		}
		return abort(evalErr, outcome)
	}

	if creationFound {
		return abort(corruptf("operation %s has creation records without idempotency outcome", commandKey), CorruptInconsistent)
	}
	if authFound {
		return abort(corruptf("operation authority %s exists without creation records", commandKey), CorruptInconsistent)
	}
	if err := ensureTransactionIDUnused(ctx, tx, req.effectiveTransactionID()); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, NotCommitted)
	}
	if !hasCreationSequenceCapacity(store, allocator) {
		return abort(fmt.Errorf("%w: canonical journal capacity for two records unavailable", protocol.ErrSequenceExhausted), NotCommitted)
	}

	prepared, intent, err := buildCreationRecords(req.Identity, req.Lease, store.highestSequence+1, store.tipDigest)
	if err != nil {
		return abort(err, NotCommitted)
	}

	if err := insertOperationAuthority(ctx, tx, intent); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertStoredCanonicalRecord(ctx, tx, prepared); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertStoredCanonicalRecord(ctx, tx, intent); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateAllocator(ctx, tx, store.highestSequence, intent.JournalSequence); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateStoreTip(ctx, tx, store.highestSequence, intent); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertCommittedIdempotency(ctx, tx, req, payloadDigest, intent); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}

	if exec.beforeCommit != nil {
		if err := exec.beforeCommit(tx); err != nil {
			return abort(fmt.Errorf("postgres: T1 pre-commit failure: %w", err), NotCommitted)
		}
	}

	if err := exec.commit(tx); err != nil {
		_ = tx.Rollback()
		finished = true
		classified := ClassifyCommitError(err)
		if classified == Committed {
			classified = Unknown
		}
		state := sqlStateOf(err)
		retry := classified == NotCommitted && (state == "40001" || state == "40P01")
		return CreateOperationResult{}, classified, fmt.Errorf("postgres: T1 commit outcome: %w", err), retry
	}
	finished = true
	return CreateOperationResult{Outcome: Committed, Record: intent}, Committed, nil, false
}

// ResolveCreateOperation performs a read-only consistent-snapshot resolution
// after an UNKNOWN or replay. It never mutates state. It returns COMMITTED only
// when the complete expected creation set and idempotency outcome exist and
// match; NOT_COMMITTED only when no part exists; CORRUPT_INCONSISTENT when
// partial/mixed/corrupt state is observed; and UNKNOWN when reads cannot prove.
func ResolveCreateOperation(ctx context.Context, db *sql.DB, req CreateOperationRequest) (CreateOperationResult, error) {
	if err := req.validate(); err != nil {
		return CreateOperationResult{Outcome: NotCommitted}, err
	}
	payloadDigest := req.payloadDigest()
	commandKey := req.Identity.OperationID

	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return CreateOperationResult{Outcome: Unknown}, fmt.Errorf("postgres: begin T1 resolution read: %w", err)
	}
	defer tx.Rollback()

	store, err := loadStoreState(ctx, tx, false)
	if err != nil {
		return CreateOperationResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if store.schemaVersion != supportedStoreSchemaVersion {
		return CreateOperationResult{Outcome: CorruptInconsistent}, fmt.Errorf("%w: %d", ErrUnsupportedSchema, store.schemaVersion)
	}
	allocator, err := loadAllocatorState(ctx, tx, false)
	if err != nil {
		return CreateOperationResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		return CreateOperationResult{Outcome: classifyResolutionReadError(err)}, err
	}

	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t1CommandScope, commandKey)
	if err != nil {
		return CreateOperationResult{Outcome: classifyResolutionReadError(err)}, err
	}
	creation, creationFound, err := readCreationSet(ctx, tx, commandKey)
	if err != nil {
		return CreateOperationResult{Outcome: classifyResolutionReadError(err)}, err
	}

	if idemFound {
		var (
			result  CreateOperationResult
			outcome CommitOutcome
			evalErr error
		)
		if creationFound {
			result, outcome, evalErr = evaluateT1ExistingCreation(req, payloadDigest, idem, creation)
		} else {
			result, outcome, evalErr = evaluateT1IdempotencyWithoutCreation(req, payloadDigest, idem)
		}
		result.Outcome = outcome
		return result, evalErr
	}

	if creationFound {
		return CreateOperationResult{Outcome: CorruptInconsistent}, corruptf("creation set exists without idempotency outcome for %s", commandKey)
	}
	if store.halted {
		return CreateOperationResult{Outcome: NotCommitted}, ErrStoreHalted
	}
	return CreateOperationResult{Outcome: NotCommitted}, nil
}

// VerifyOperationCreation reads and verifies the complete T1 creation set,
// canonical payload digests, operation-local and global creation links, and
// operation head projection. It is read-only.
func VerifyOperationCreation(ctx context.Context, db *sql.DB, operationID string) (OperationCreationRecords, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return OperationCreationRecords{}, fmt.Errorf("postgres: begin creation verification read: %w", err)
	}
	defer tx.Rollback()

	store, err := loadStoreState(ctx, tx, false)
	if err != nil {
		return OperationCreationRecords{}, err
	}
	if store.schemaVersion != supportedStoreSchemaVersion {
		return OperationCreationRecords{}, fmt.Errorf("%w: %d", ErrUnsupportedSchema, store.schemaVersion)
	}
	allocator, err := loadAllocatorState(ctx, tx, false)
	if err != nil {
		return OperationCreationRecords{}, err
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		return OperationCreationRecords{}, err
	}
	creation, found, err := readCreationSet(ctx, tx, operationID)
	if err != nil {
		return OperationCreationRecords{}, err
	}
	if !found {
		return OperationCreationRecords{}, fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, operationID)
	}
	return creation, nil
}

func buildCreationRecords(identity protocol.OperationIdentity, lease protocol.Lease, firstSequence uint64, previousGlobalTip string) (protocol.Record, protocol.Record, error) {
	if firstSequence == 0 || firstSequence >= math.MaxUint64 {
		return protocol.Record{}, protocol.Record{}, protocol.ErrSequenceExhausted
	}
	prepared := protocol.Record{
		Identity:           identity.Copy(),
		TransitionType:     protocol.TransitionOperationCreated,
		PriorState:         "",
		State:              protocol.StatePrepared,
		ExecutionAttempt:   1,
		ExecutionCount:     0,
		RecoveryOwner:      lease.RecoveryOwner,
		RecoveryGeneration: lease.RecoveryGeneration,
		FencingGeneration:  identity.FencingGeneration,
		EvidenceDigest:     identity.Digest(),
		EvidenceAssurance:  protocol.AssuranceModelOnly,
		JournalSequence:    firstSequence,
		PreviousDigest:     previousGlobalTip,
	}
	prepared.RecordDigest = prepared.Digest()
	if err := prepared.Validate(); err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}

	intent := prepared
	intent.TransitionType = protocol.TransitionIntentDurable
	intent.PriorState = protocol.StatePrepared
	intent.State = protocol.StateIntentDurable
	intent.JournalSequence = firstSequence + 1
	intent.PreviousDigest = prepared.RecordDigest
	intent.RecordDigest = intent.Digest()
	if err := intent.Validate(); err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}
	return prepared, intent, nil
}

type storeState struct {
	schemaVersion   int64
	highestSequence uint64
	tipDigest       string
	halted          bool
}

func loadStoreState(ctx context.Context, q queryRower, forUpdate bool) (storeState, error) {
	query := `SELECT schema_version,
       journal_highest_sequence::text,
       journal_global_tip_digest,
       halt_scope,
       halt_status
FROM apex_store_state
WHERE singleton = TRUE`
	if forUpdate {
		query += " FOR UPDATE"
	}
	var schemaVersion int64
	var highText string
	var tip, haltScope, haltStatus sql.NullString
	if err := q.QueryRowContext(ctx, query).Scan(&schemaVersion, &highText, &tip, &haltScope, &haltStatus); err != nil {
		if err == sql.ErrNoRows {
			return storeState{}, corruptf("store state row is missing")
		}
		return storeState{}, err
	}
	high, err := parseUintField("journal_highest_sequence", highText)
	if err != nil {
		return storeState{}, err
	}
	tipDigest := ""
	if tip.Valid {
		tipDigest = tip.String
	}
	if tipDigest != "" && !isLowerHexDigest(tipDigest) {
		return storeState{}, corruptf("journal_global_tip_digest is malformed")
	}
	halted := !haltStatus.Valid || haltStatus.String != "ACTIVE" || (haltScope.Valid && haltScope.String != "")
	return storeState{
		schemaVersion:   schemaVersion,
		highestSequence: high,
		tipDigest:       tipDigest,
		halted:          halted,
	}, nil
}

type allocatorState struct {
	highWatermark uint64
	maximum       uint64
}

func loadAllocatorState(ctx context.Context, q queryRower, forUpdate bool) (allocatorState, error) {
	query := `SELECT high_watermark::text, maximum::text
FROM apex_sequence_allocators
WHERE allocator_name = 'canonical_journal_sequence'`
	if forUpdate {
		query += " FOR UPDATE"
	}
	var highText, maxText string
	if err := q.QueryRowContext(ctx, query).Scan(&highText, &maxText); err != nil {
		if err == sql.ErrNoRows {
			return allocatorState{}, corruptf("canonical journal allocator row is missing")
		}
		return allocatorState{}, err
	}
	high, err := parseUintField("high_watermark", highText)
	if err != nil {
		return allocatorState{}, err
	}
	maximum, err := parseUintField("maximum", maxText)
	if err != nil {
		return allocatorState{}, err
	}
	return allocatorState{highWatermark: high, maximum: maximum}, nil
}

func verifyGlobalChainState(ctx context.Context, q queryRower, store storeState, allocator allocatorState) error {
	if allocator.highWatermark != store.highestSequence {
		return corruptf("allocator high-watermark %d disagrees with store sequence %d", allocator.highWatermark, store.highestSequence)
	}
	if allocator.maximum < allocator.highWatermark {
		return corruptf("allocator maximum %d below high-watermark %d", allocator.maximum, allocator.highWatermark)
	}
	var countText, minText, maxText string
	if err := q.QueryRowContext(ctx, `
SELECT COUNT(*)::text,
       COALESCE(MIN(journal_sequence), 0)::text,
       COALESCE(MAX(journal_sequence), 0)::text
FROM apex_canonical_records`).Scan(&countText, &minText, &maxText); err != nil {
		return err
	}
	count, err := parseUintField("canonical record count", countText)
	if err != nil {
		return err
	}
	minimum, err := parseUintField("canonical minimum sequence", minText)
	if err != nil {
		return err
	}
	maximum, err := parseUintField("canonical maximum sequence", maxText)
	if err != nil {
		return err
	}
	if store.highestSequence == 0 {
		if count != 0 || minimum != 0 || maximum != 0 {
			return corruptf("canonical records exist at global sequence zero")
		}
		if store.tipDigest != "" {
			return corruptf("global tip digest exists at sequence zero")
		}
		return nil
	}
	if count != store.highestSequence || minimum != 1 || maximum != store.highestSequence {
		return corruptf("canonical global sequence is not contiguous: count=%d min=%d max=%d highest=%d",
			count, minimum, maximum, store.highestSequence)
	}
	if store.tipDigest == "" {
		return corruptf("global tip digest missing at sequence %d", store.highestSequence)
	}
	var digest string
	err = q.QueryRowContext(ctx, `
SELECT record_digest
FROM apex_canonical_records
WHERE journal_sequence = $1::numeric`, strconv.FormatUint(store.highestSequence, 10)).Scan(&digest)
	if err == sql.ErrNoRows {
		return corruptf("global tip record missing at sequence %d", store.highestSequence)
	}
	if err != nil {
		return err
	}
	if digest != store.tipDigest {
		return corruptf("global tip digest mismatch at sequence %d", store.highestSequence)
	}
	return nil
}

func hasCreationSequenceCapacity(store storeState, allocator allocatorState) bool {
	if store.highestSequence > math.MaxUint64-2 {
		return false
	}
	if allocator.highWatermark != store.highestSequence {
		return false
	}
	return allocator.maximum >= store.highestSequence+2
}

type operationAuthority struct {
	Identity            protocol.OperationIdentity
	Lease               protocol.Lease
	FencingGeneration   uint64
	CounterGeneration   uint64
	BudgetMaximum       uint64
	BudgetCurrent       uint64
	LatestSequence      uint64
	LatestDigest        string
	LatestState         string
	OutstandingEffectID string
	Terminal            bool
	ProjectionVersion   int64
	ProjectionCurrent   bool
}

func loadOperationAuthority(ctx context.Context, q queryRower, operationID string) (operationAuthority, bool, error) {
	var (
		attemptID, opID, externalID, idempotencyKey, fingerprint, intentDigest string
		protocolEpochText, recoveryGenText, fencingGenText, counterGenText     string
		budgetMaxText, budgetCurrentText, latestSequenceText                   string
		recoveryOwner, latestDigest, latestState                               string
		outstandingEffectID                                                    sql.NullString
		terminal, projectionCurrent                                            bool
		projectionVersion                                                      int64
	)
	err := q.QueryRowContext(ctx, `
SELECT operation_id,
       attempt_id,
       external_effect_id,
       idempotency_key,
       effect_fingerprint,
       intent_digest,
       protocol_epoch::text,
       recovery_owner,
       recovery_generation::text,
       fencing_generation::text,
       counter_generation::text,
       reconciliation_budget_maximum::text,
       reconciliation_budget_current::text,
       latest_sequence::text,
       COALESCE(latest_digest, ''),
       latest_state,
       outstanding_effect_id,
       terminal,
       projection_version,
       projection_current
FROM apex_operations
WHERE operation_id = $1`, operationID).Scan(
		&opID,
		&attemptID,
		&externalID,
		&idempotencyKey,
		&fingerprint,
		&intentDigest,
		&protocolEpochText,
		&recoveryOwner,
		&recoveryGenText,
		&fencingGenText,
		&counterGenText,
		&budgetMaxText,
		&budgetCurrentText,
		&latestSequenceText,
		&latestDigest,
		&latestState,
		&outstandingEffectID,
		&terminal,
		&projectionVersion,
		&projectionCurrent,
	)
	if err == sql.ErrNoRows {
		return operationAuthority{}, false, nil
	}
	if err != nil {
		return operationAuthority{}, false, err
	}
	protocolEpoch, err := parseUintField("protocol_epoch", protocolEpochText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	recoveryGen, err := parseUintField("recovery_generation", recoveryGenText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	fencingGen, err := parseUintField("fencing_generation", fencingGenText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	counterGen, err := parseUintField("counter_generation", counterGenText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	budgetMax, err := parseUintField("reconciliation_budget_maximum", budgetMaxText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	budgetCurrent, err := parseUintField("reconciliation_budget_current", budgetCurrentText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	latestSeq, err := parseUintField("latest_sequence", latestSequenceText)
	if err != nil {
		return operationAuthority{}, false, err
	}
	if latestDigest != "" && !isLowerHexDigest(latestDigest) {
		return operationAuthority{}, false, corruptf("operation %s latest_digest is malformed", operationID)
	}
	if outstandingEffectID.Valid && outstandingEffectID.String == "" {
		return operationAuthority{}, false, corruptf("operation %s outstanding_effect_id is empty", operationID)
	}
	outstandingEffect := ""
	if outstandingEffectID.Valid {
		outstandingEffect = outstandingEffectID.String
	}
	return operationAuthority{
		Identity: protocol.OperationIdentity{
			AttemptID:         attemptID,
			OperationID:       opID,
			ExternalEffectID:  externalID,
			IdempotencyKey:    idempotencyKey,
			EffectFingerprint: fingerprint,
			IntentDigest:      intentDigest,
			ProtocolEpoch:     protocol.ProtocolEpoch(protocolEpoch),
			FencingGeneration: fencingGen,
		},
		Lease: protocol.Lease{
			RecoveryOwner:      recoveryOwner,
			RecoveryGeneration: recoveryGen,
		},
		FencingGeneration:   fencingGen,
		CounterGeneration:   counterGen,
		BudgetMaximum:       budgetMax,
		BudgetCurrent:       budgetCurrent,
		LatestSequence:      latestSeq,
		LatestDigest:        latestDigest,
		LatestState:         latestState,
		OutstandingEffectID: outstandingEffect,
		Terminal:            terminal,
		ProjectionVersion:   projectionVersion,
		ProjectionCurrent:   projectionCurrent,
	}, true, nil
}

type idempotencyRecord struct {
	TransactionID   string
	PayloadDigest   string
	Outcome         string
	OperationID     sql.NullString
	JournalSequence sql.NullString
	RecordDigest    sql.NullString
}

func loadIdempotencyOutcome(ctx context.Context, q queryRower, scope, key string) (idempotencyRecord, bool, error) {
	var row idempotencyRecord
	err := q.QueryRowContext(ctx, `
SELECT transaction_id,
       payload_digest,
       outcome,
       operation_id,
       journal_sequence::text,
       record_digest
FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2`, scope, key).Scan(
		&row.TransactionID,
		&row.PayloadDigest,
		&row.Outcome,
		&row.OperationID,
		&row.JournalSequence,
		&row.RecordDigest,
	)
	if err == sql.ErrNoRows {
		return idempotencyRecord{}, false, nil
	}
	if err != nil {
		return idempotencyRecord{}, false, err
	}
	return row, true, nil
}

func ensureTransactionIDUnused(ctx context.Context, tx *sql.Tx, transactionID string) error {
	var existing string
	err := tx.QueryRowContext(ctx, `
SELECT command_key
FROM apex_idempotency_outcomes
WHERE transaction_id = $1`, transactionID).Scan(&existing)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: transaction ID %s already bound to another command", ErrOperationConflict, transactionID)
}

func insertOperationAuthority(ctx context.Context, tx *sql.Tx, intent protocol.Record) error {
	identity := intent.Identity
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_operations (
    operation_id,
    attempt_id,
    external_effect_id,
    idempotency_key,
    effect_fingerprint,
    intent_digest,
    protocol_epoch,
    recovery_owner,
    recovery_generation,
    fencing_generation,
    counter_generation,
    reconciliation_budget_maximum,
    reconciliation_budget_current,
    latest_sequence,
    latest_digest,
    latest_state,
    terminal,
    projection_version,
    projection_current
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7::numeric,
    $8, $9::numeric, $10::numeric, $11::numeric,
    $12::numeric, $13::numeric, $14::numeric, $15,
    $16, $17, $18, $19
)`,
		identity.OperationID,
		identity.AttemptID,
		identity.ExternalEffectID,
		identity.IdempotencyKey,
		identity.EffectFingerprint,
		identity.IntentDigest,
		strconv.FormatUint(uint64(identity.ProtocolEpoch), 10),
		intent.RecoveryOwner,
		strconv.FormatUint(intent.RecoveryGeneration, 10),
		strconv.FormatUint(intent.FencingGeneration, 10),
		"0",
		strconv.FormatUint(t1ReconciliationBudgetMaximum, 10),
		"0",
		strconv.FormatUint(intent.JournalSequence, 10),
		intent.RecordDigest,
		string(intent.State),
		false,
		int64(1),
		true,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("operation authority insert affected %d rows", rows)
	}
	return nil
}

func insertStoredCanonicalRecord(ctx context.Context, tx *sql.Tx, record protocol.Record) error {
	payload := EncodeCanonicalRecord(record)
	payloadHex := hex.EncodeToString(payload)
	payloadSHA := canonicalPayloadSHA256(payload)
	var previous any
	if record.PreviousDigest == "" {
		previous = nil
	} else {
		if !isLowerHexDigest(record.PreviousDigest) {
			return corruptf("record previous digest is malformed")
		}
		previous = record.PreviousDigest
	}
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_canonical_records (
    operation_id,
    journal_sequence,
    record_digest,
    previous_digest,
    record_format_version,
    digest_algorithm_id,
    payload_canonical_hex,
    payload_canonical_sha256
)
VALUES ($1, $2::numeric, $3, $4, $5, $6, $7, $8)`,
		record.Identity.OperationID,
		strconv.FormatUint(record.JournalSequence, 10),
		record.RecordDigest,
		previous,
		RecordFormatVersion,
		DigestAlgorithmID,
		payloadHex,
		payloadSHA,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("canonical record insert affected %d rows", rows)
	}
	return nil
}

func updateAllocator(ctx context.Context, tx *sql.Tx, previous, next uint64) error {
	result, err := tx.ExecContext(ctx, `
UPDATE apex_sequence_allocators
SET high_watermark = $2::numeric,
    updated_at = clock_timestamp()
WHERE allocator_name = 'canonical_journal_sequence'
  AND high_watermark = $1::numeric`,
		strconv.FormatUint(previous, 10),
		strconv.FormatUint(next, 10),
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("allocator update affected %d rows", rows)
	}
	return nil
}

func updateStoreTip(ctx context.Context, tx *sql.Tx, previous uint64, intent protocol.Record) error {
	result, err := tx.ExecContext(ctx, `
UPDATE apex_store_state
SET journal_highest_sequence = $2::numeric,
    journal_global_tip_digest = $3,
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND journal_highest_sequence = $1::numeric`,
		strconv.FormatUint(previous, 10),
		strconv.FormatUint(intent.JournalSequence, 10),
		intent.RecordDigest,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("store tip update affected %d rows", rows)
	}
	return nil
}

func insertCommittedIdempotency(ctx context.Context, tx *sql.Tx, req CreateOperationRequest, payloadDigest string, intent protocol.Record) error {
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_idempotency_outcomes (
    command_scope,
    command_key,
    transaction_id,
    payload_digest,
    outcome,
    operation_id,
    journal_sequence,
    record_digest
)
VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8)`,
		t1CommandScope,
		req.Identity.OperationID,
		req.effectiveTransactionID(),
		payloadDigest,
		string(Committed),
		intent.Identity.OperationID,
		strconv.FormatUint(intent.JournalSequence, 10),
		intent.RecordDigest,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("idempotency outcome insert affected %d rows", rows)
	}
	return nil
}

func idempotencyMatchesCreation(idem idempotencyRecord, operationID string, creation OperationCreationRecords) bool {
	if !idem.OperationID.Valid || idem.OperationID.String != operationID {
		return false
	}
	if !idem.JournalSequence.Valid || idem.JournalSequence.String != strconv.FormatUint(creation.Intent.JournalSequence, 10) {
		return false
	}
	if !idem.RecordDigest.Valid || idem.RecordDigest.String != creation.Intent.RecordDigest {
		return false
	}
	return true
}

func readCreationSet(ctx context.Context, q queryRower, operationID string) (OperationCreationRecords, bool, error) {
	auth, authFound, err := loadOperationAuthority(ctx, q, operationID)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return OperationCreationRecords{}, false, err
		}
		return OperationCreationRecords{}, false, err
	}
	if !authFound {
		var count int
		if err := q.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM apex_canonical_records
WHERE operation_id = $1`, operationID).Scan(&count); err != nil {
			return OperationCreationRecords{}, false, err
		}
		if count != 0 {
			return OperationCreationRecords{}, false, corruptf("canonical records exist without operation authority for %s", operationID)
		}
		return OperationCreationRecords{}, false, nil
	}

	rows, err := q.QueryContext(ctx, `
SELECT journal_sequence::text,
       record_digest,
       previous_digest,
       record_format_version,
       digest_algorithm_id,
       payload_canonical_hex,
       payload_canonical_sha256
FROM apex_canonical_records
WHERE operation_id = $1
ORDER BY apex_canonical_records.journal_sequence ASC`, operationID)
	if err != nil {
		return OperationCreationRecords{}, false, err
	}
	var records []protocol.Record
	for rows.Next() {
		var (
			seqText, recordDigest, payloadHex, payloadSHA string
			previous                                      sql.NullString
			formatVersion                                 int64
			algorithmID                                   string
		)
		if err := rows.Scan(&seqText, &recordDigest, &previous, &formatVersion, &algorithmID, &payloadHex, &payloadSHA); err != nil {
			rows.Close()
			return OperationCreationRecords{}, false, err
		}
		record, err := decodeStoredRecord(operationID, seqText, recordDigest, previous, formatVersion, algorithmID, payloadHex, payloadSHA)
		if err != nil {
			rows.Close()
			return OperationCreationRecords{}, false, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return OperationCreationRecords{}, false, err
	}
	if err := rows.Close(); err != nil {
		return OperationCreationRecords{}, false, err
	}
	if len(records) < 2 {
		return OperationCreationRecords{}, false, corruptf("operation %s has incomplete creation records: %d", operationID, len(records))
	}

	prepared := records[0]
	intent := records[1]
	if err := validateCreationPair(prepared, intent); err != nil {
		return OperationCreationRecords{}, false, err
	}
	if err := verifyPreparedGlobalLink(ctx, q, prepared); err != nil {
		return OperationCreationRecords{}, false, err
	}
	for i := 2; i < len(records); i++ {
		if records[i].JournalSequence <= records[i-1].JournalSequence {
			return OperationCreationRecords{}, false, corruptf("operation %s sequence order is not strictly increasing", operationID)
		}
		if records[i].PreviousDigest != records[i-1].RecordDigest {
			return OperationCreationRecords{}, false, corruptf("operation %s record chain fork at sequence %d", operationID, records[i].JournalSequence)
		}
	}
	expected := canonicalAuthorityState{
		Identity: prepared.Identity,
		Lease: protocol.Lease{
			RecoveryOwner:      prepared.RecoveryOwner,
			RecoveryGeneration: prepared.RecoveryGeneration,
		},
		State:             intent.State,
		FencingGeneration: prepared.FencingGeneration,
		CounterGeneration: prepared.CounterGeneration,
		CounterRequestID:  prepared.CounterRequestID,
	}
	var takeoverRecords []protocol.Record
	for i := 2; i < len(records); i++ {
		record := records[i]
		var err error
		if record.TransitionType == protocol.TransitionLeaseTakeover {
			expected, err = validateCanonicalTakeoverTransition(records[i-1], record, expected)
			if err == nil {
				takeoverRecords = append(takeoverRecords, record)
			}
		} else {
			expected, err = validateCanonicalOrdinaryTransition(records[i-1], record, expected)
		}
		if err != nil {
			return OperationCreationRecords{}, false, err
		}
	}
	if auth.Identity != expected.Identity || auth.Lease != expected.Lease ||
		auth.FencingGeneration != expected.FencingGeneration ||
		auth.CounterGeneration != expected.CounterGeneration {
		return OperationCreationRecords{}, false, corruptf("operation %s authority identity/lease/fencing/counter disagrees with canonical history", operationID)
	}
	events, err := loadLeaseTakeoverEvents(ctx, q, operationID)
	if err != nil {
		return OperationCreationRecords{}, false, err
	}
	if len(events) != len(takeoverRecords) {
		return OperationCreationRecords{}, false, corruptf("operation %s has %d takeover events for %d canonical takeovers", operationID, len(events), len(takeoverRecords))
	}
	for i, record := range takeoverRecords {
		want := leaseTakeoverEventForRecord(record)
		if events[i] != want {
			return OperationCreationRecords{}, false, corruptf("operation %s takeover event at sequence %d disagrees with canonical record", operationID, record.JournalSequence)
		}
	}
	if !auth.ProjectionCurrent || auth.ProjectionVersion <= 0 {
		return OperationCreationRecords{}, false, corruptf("operation %s projection metadata is invalid", operationID)
	}
	latest := records[len(records)-1]
	if auth.LatestSequence != latest.JournalSequence || auth.LatestDigest != latest.RecordDigest || auth.LatestState != string(latest.State) {
		return OperationCreationRecords{}, false, corruptf("operation %s head projection disagrees with canonical history", operationID)
	}
	if auth.Terminal != protocol.IsTerminal(latest.State) {
		return OperationCreationRecords{}, false, corruptf("operation %s terminal flag disagrees with canonical state", operationID)
	}
	if len(records) == 2 {
		if auth.CounterGeneration != 0 ||
			auth.BudgetMaximum != t1ReconciliationBudgetMaximum ||
			auth.BudgetCurrent != 0 ||
			auth.ProjectionVersion != 1 {
			return OperationCreationRecords{}, false, corruptf("operation %s initial authority budget/counter/projection metadata is invalid", operationID)
		}
	}

	return OperationCreationRecords{
		OperationID: operationID,
		Identity:    prepared.Identity,
		Lease: protocol.Lease{
			RecoveryOwner:      prepared.RecoveryOwner,
			RecoveryGeneration: prepared.RecoveryGeneration,
		},
		Prepared: prepared,
		Intent:   intent,
		Latest:   latest,
		Records:  records,
	}, true, nil
}

func decodeStoredRecord(
	operationID, seqText, recordDigest string,
	previous sql.NullString,
	formatVersion int64,
	algorithmID, payloadHex, payloadSHA string,
) (protocol.Record, error) {
	seq, err := parseUintField("journal_sequence", seqText)
	if err != nil {
		return protocol.Record{}, err
	}
	if formatVersion != RecordFormatVersion {
		return protocol.Record{}, corruptf("unsupported record format version %d", formatVersion)
	}
	if algorithmID != DigestAlgorithmID {
		return protocol.Record{}, corruptf("unsupported digest algorithm %q", algorithmID)
	}
	payload, err := hex.DecodeString(payloadHex)
	if err != nil {
		return protocol.Record{}, corruptf("canonical payload hex is invalid: %v", err)
	}
	if canonicalPayloadSHA256(payload) != payloadSHA {
		return protocol.Record{}, corruptf("canonical payload digest mismatch at sequence %d", seq)
	}
	record, err := DecodeCanonicalRecord(payload)
	if err != nil {
		return protocol.Record{}, corruptf("decode canonical payload at sequence %d: %v", seq, err)
	}
	expectedPrevious := ""
	if previous.Valid {
		expectedPrevious = previous.String
	}
	if record.JournalSequence != seq {
		return protocol.Record{}, corruptf("decoded sequence %d disagrees with stored sequence %d", record.JournalSequence, seq)
	}
	if record.Identity.OperationID != operationID {
		return protocol.Record{}, corruptf("decoded operation ID mismatch at sequence %d", seq)
	}
	if record.RecordDigest != recordDigest {
		return protocol.Record{}, corruptf("stored record digest mismatch at sequence %d", seq)
	}
	if record.PreviousDigest != expectedPrevious {
		return protocol.Record{}, corruptf("stored previous digest mismatch at sequence %d", seq)
	}
	if !isLowerHexDigest(recordDigest) || recordDigest != record.RecordDigest {
		return protocol.Record{}, corruptf("record digest is malformed at sequence %d", seq)
	}
	if record.Digest() != record.RecordDigest {
		return protocol.Record{}, corruptf("source v1 digest mismatch at sequence %d", seq)
	}
	if err := record.Validate(); err != nil {
		return protocol.Record{}, corruptf("record validation failed at sequence %d: %v", seq, err)
	}
	return record, nil
}

func validateCreationPair(prepared, intent protocol.Record) error {
	if prepared.JournalSequence == 0 || prepared.JournalSequence == math.MaxUint64 {
		return corruptf("invalid prepared sequence %d", prepared.JournalSequence)
	}
	if intent.JournalSequence != prepared.JournalSequence+1 {
		return corruptf("creation records are not consecutive: %d and %d", prepared.JournalSequence, intent.JournalSequence)
	}
	if prepared.TransitionType != protocol.TransitionOperationCreated ||
		prepared.PriorState != "" ||
		prepared.State != protocol.StatePrepared ||
		prepared.ExecutionAttempt != 1 ||
		prepared.ExecutionCount != 0 {
		return corruptf("prepared record is not exact OPERATION_CREATED/PREPARED")
	}
	if intent.TransitionType != protocol.TransitionIntentDurable ||
		intent.PriorState != protocol.StatePrepared ||
		intent.State != protocol.StateIntentDurable ||
		intent.ExecutionAttempt != 1 ||
		intent.ExecutionCount != 0 {
		return corruptf("intent record is not exact INTENT_DURABLE")
	}
	if prepared.CounterGeneration != 0 ||
		prepared.CounterRequestID != "" ||
		prepared.EvidenceID != "" ||
		prepared.Evidence != (protocol.Evidence{}) ||
		prepared.ExecutionAuthorizationID != "" ||
		prepared.RetryAuthorizationID != "" ||
		prepared.TakeoverID != "" ||
		prepared.PreviousOwner != "" ||
		prepared.PreviousRecoveryGeneration != 0 ||
		prepared.PreviousFencingGeneration != 0 {
		return corruptf("prepared record contains fields inconsistent with T1 creation")
	}
	if intent.Identity != prepared.Identity ||
		intent.RecoveryOwner != prepared.RecoveryOwner ||
		intent.RecoveryGeneration != prepared.RecoveryGeneration ||
		intent.FencingGeneration != prepared.FencingGeneration ||
		intent.CounterGeneration != 0 ||
		intent.CounterRequestID != "" ||
		intent.EvidenceID != "" ||
		intent.Evidence != (protocol.Evidence{}) ||
		intent.ExecutionAuthorizationID != "" ||
		intent.RetryAuthorizationID != "" ||
		intent.TakeoverID != "" ||
		intent.PreviousOwner != "" ||
		intent.PreviousRecoveryGeneration != 0 ||
		intent.PreviousFencingGeneration != 0 {
		return corruptf("intent record contains fields inconsistent with T1 creation")
	}
	if prepared.EvidenceDigest != prepared.Identity.Digest() ||
		prepared.EvidenceAssurance != protocol.AssuranceModelOnly ||
		prepared.ObservationType != "" ||
		intent.EvidenceDigest != prepared.EvidenceDigest ||
		intent.EvidenceAssurance != prepared.EvidenceAssurance ||
		intent.ObservationType != "" {
		return corruptf("creation records have invalid evidence binding")
	}
	if intent.PreviousDigest != prepared.RecordDigest {
		return corruptf("INTENT_DURABLE does not link to PREPARED digest")
	}
	return nil
}

func verifyPreparedGlobalLink(ctx context.Context, q queryRower, prepared protocol.Record) error {
	if prepared.JournalSequence == 1 {
		if prepared.PreviousDigest != "" {
			return corruptf("genesis PREPARED record must have empty previous digest")
		}
		return nil
	}
	var digest string
	err := q.QueryRowContext(ctx, `
SELECT record_digest
FROM apex_canonical_records
WHERE journal_sequence = $1::numeric`,
		strconv.FormatUint(prepared.JournalSequence-1, 10),
	).Scan(&digest)
	if err == sql.ErrNoRows {
		return corruptf("PREPARED global predecessor at sequence %d is missing", prepared.JournalSequence-1)
	}
	if err != nil {
		return err
	}
	if digest != prepared.PreviousDigest {
		return corruptf("PREPARED previous digest does not match global predecessor at sequence %d", prepared.JournalSequence-1)
	}
	return nil
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func parseUintField(name, text string) (uint64, error) {
	v, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, corruptf("%s is not a valid uint64: %v", name, err)
	}
	return v, nil
}

func isLowerHexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func sqlStateOf(err error) string {
	if err == nil {
		return ""
	}
	var pqErr interface{ SQLState() string }
	if errors.As(err, &pqErr) {
		return pqErr.SQLState()
	}
	return ""
}
