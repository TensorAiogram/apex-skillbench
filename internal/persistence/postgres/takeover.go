package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

const t9CommandScope = "T9_LEASE_TAKEOVER"

var (
	// ErrTakeoverConflict reports reuse of a command key or takeover identity
	// for a conflicting takeover payload.
	ErrTakeoverConflict = errors.New("postgres: conflicting lease takeover")
)

// TakeoverRequest is the T9 ownership/fencing takeover request. Expected head,
// command key, and transaction ID are optional; the takeover ID and canonical
// journal links are always derived inside the transaction.
type TakeoverRequest struct {
	OperationID                string
	PreviousOwner              string
	PreviousRecoveryGeneration uint64
	PreviousFencingGeneration  uint64
	NewOwner                   string
	ExpectedHeadSequence       uint64
	ExpectedHeadDigest         string
	CommandKey                 string
	TransactionID              string
}

// TakeoverResult carries the T9 outcome and, when committed or replayed, the
// durable lease, canonical takeover record, and canonical-mirror event.
type TakeoverResult struct {
	Outcome  CommitOutcome
	Lease    protocol.Lease
	Record   protocol.Record
	Event    protocol.LeaseTakeoverEvent
	Replayed bool
}

type normalizedTakeoverRequest struct {
	req           TakeoverRequest
	payloadDigest string
	commandKey    string
	transactionID string
}

func takeoverPayloadDigest(req TakeoverRequest) string {
	b := []byte("APEX_T9_LEASE_TAKEOVER_V1")
	fields := []string{
		req.OperationID,
		req.PreviousOwner,
		req.NewOwner,
		req.ExpectedHeadDigest,
	}
	for _, field := range fields {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, req.PreviousRecoveryGeneration)
	b = appendUint64(b, req.PreviousFencingGeneration)
	b = appendUint64(b, req.ExpectedHeadSequence)
	return canonicalPayloadSHA256(b)
}

func normalizeTakeoverRequest(req TakeoverRequest) (normalizedTakeoverRequest, error) {
	if req.ExpectedHeadDigest != "" && !isLowerHexDigest(req.ExpectedHeadDigest) {
		return normalizedTakeoverRequest{}, fmt.Errorf("%w: malformed expected head digest", ErrStaleHead)
	}
	if req.CommandKey != "" && strings.TrimSpace(req.CommandKey) == "" {
		return normalizedTakeoverRequest{}, fmt.Errorf("postgres: T9 command key cannot be whitespace-only")
	}
	if req.TransactionID != "" && strings.TrimSpace(req.TransactionID) == "" {
		return normalizedTakeoverRequest{}, fmt.Errorf("postgres: T9 transaction ID cannot be whitespace-only")
	}
	digest := takeoverPayloadDigest(req)
	commandKey := req.CommandKey
	if commandKey == "" {
		commandKey = req.OperationID + ":" + digest
	}
	transactionID := req.TransactionID
	if transactionID == "" {
		transactionID = t9CommandScope + ":" + commandKey
	}
	return normalizedTakeoverRequest{
		req:           req,
		payloadDigest: digest,
		commandKey:    commandKey,
		transactionID: transactionID,
	}, nil
}

func takeoverRecordMatchesRequest(record protocol.Record, norm normalizedTakeoverRequest) bool {
	req := norm.req
	if record.TransitionType != protocol.TransitionLeaseTakeover {
		return false
	}
	if record.Identity.OperationID != req.OperationID ||
		record.PreviousOwner != req.PreviousOwner ||
		record.PreviousRecoveryGeneration != req.PreviousRecoveryGeneration ||
		record.PreviousFencingGeneration != req.PreviousFencingGeneration ||
		record.RecoveryOwner != req.NewOwner {
		return false
	}
	if req.ExpectedHeadSequence != 0 && record.JournalSequence != req.ExpectedHeadSequence+1 {
		return false
	}
	if req.ExpectedHeadDigest != "" && record.PreviousDigest != req.ExpectedHeadDigest {
		return false
	}
	return true
}

func checkExpectedTakeoverHead(req TakeoverRequest, auth operationAuthority) error {
	if req.ExpectedHeadSequence != 0 && req.ExpectedHeadSequence != auth.LatestSequence {
		return fmt.Errorf("%w: sequence %d, authoritative head %d", ErrStaleHead, req.ExpectedHeadSequence, auth.LatestSequence)
	}
	if req.ExpectedHeadDigest != "" && req.ExpectedHeadDigest != auth.LatestDigest {
		return fmt.Errorf("%w: digest does not match authoritative head", ErrStaleHead)
	}
	return nil
}

func buildTakeoverRecord(auth operationAuthority, latest protocol.Record, norm normalizedTakeoverRequest, nextSequence uint64) (protocol.Record, protocol.LeaseTakeoverEvent, error) {
	req := norm.req
	if nextSequence == 0 {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, protocol.ErrSequenceExhausted
	}
	if req.PreviousOwner == "" || req.PreviousRecoveryGeneration == 0 {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, protocol.ErrStaleOwner
	}
	if req.PreviousFencingGeneration == 0 {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, protocol.ErrStaleFencing
	}
	if req.NewOwner == "" || req.NewOwner == req.PreviousOwner {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, protocol.ErrLeaseConflict
	}
	if auth.Lease.RecoveryGeneration == math.MaxUint64 || auth.FencingGeneration == math.MaxUint64 {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, protocol.ErrSequenceExhausted
	}
	newRecovery := auth.Lease.RecoveryGeneration + 1
	newFencing := auth.FencingGeneration + 1
	identity := latest.Identity.Copy()
	identity.FencingGeneration = newFencing
	takeoverID := fmt.Sprintf("takeover-%s-%d", latest.Identity.OperationID, nextSequence)
	evidenceAssurance := latest.EvidenceAssurance
	if evidenceAssurance == "" {
		evidenceAssurance = protocol.AssuranceModelOnly
	}
	evidenceDigest := latest.EvidenceDigest
	if evidenceDigest == "" {
		evidenceDigest = "lease-takeover:" + req.PreviousOwner + ":" + req.NewOwner
	}
	record := protocol.Record{
		Identity:                   identity,
		TransitionType:             protocol.TransitionLeaseTakeover,
		PriorState:                 latest.State,
		State:                      latest.State,
		ExecutionAttempt:           latest.ExecutionAttempt,
		ExecutionCount:             latest.ExecutionCount,
		RecoveryOwner:              req.NewOwner,
		RecoveryGeneration:         newRecovery,
		FencingGeneration:          newFencing,
		CounterGeneration:          latest.CounterGeneration,
		CounterRequestID:           latest.CounterRequestID,
		EvidenceID:                 latest.EvidenceID,
		EvidenceDigest:             evidenceDigest,
		EvidenceAssurance:          evidenceAssurance,
		ObservationType:            latest.ObservationType,
		Evidence:                   latest.Evidence,
		ExecutionAuthorizationID:   latest.ExecutionAuthorizationID,
		RetryAuthorizationID:       latest.RetryAuthorizationID,
		TakeoverID:                 takeoverID,
		PreviousOwner:              req.PreviousOwner,
		PreviousRecoveryGeneration: req.PreviousRecoveryGeneration,
		PreviousFencingGeneration:  req.PreviousFencingGeneration,
	}
	if record.TakeoverID == "" ||
		record.PreviousOwner == "" ||
		record.RecoveryOwner == "" ||
		record.RecoveryOwner == record.PreviousOwner ||
		record.RecoveryGeneration != req.PreviousRecoveryGeneration+1 ||
		record.FencingGeneration != req.PreviousFencingGeneration+1 ||
		record.Identity.FencingGeneration != record.FencingGeneration {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, protocol.ErrLeaseConflict
	}
	if err := record.Validate(); err != nil {
		return protocol.Record{}, protocol.LeaseTakeoverEvent{}, err
	}
	record.JournalSequence = nextSequence
	record.PreviousDigest = latest.RecordDigest
	record.RecordDigest = record.Digest()
	return record, leaseTakeoverEventForRecord(record), nil
}

func updateOperationTakeover(ctx context.Context, tx *sql.Tx, previous operationAuthority, record protocol.Record) error {
	result, err := tx.ExecContext(ctx, `
UPDATE apex_operations
SET recovery_owner = $4,
    recovery_generation = $5::numeric,
    fencing_generation = $6::numeric,
    latest_sequence = $7::numeric,
    latest_digest = $8,
    latest_state = $9,
    terminal = $10,
    projection_version = $11,
    updated_at = clock_timestamp()
WHERE operation_id = $1
  AND recovery_owner = $2
  AND recovery_generation = $3::numeric
  AND fencing_generation = $12::numeric
  AND latest_sequence = $13::numeric
  AND latest_digest = $14
  AND projection_version = $15
  AND projection_current = TRUE`,
		previous.Identity.OperationID,
		previous.Lease.RecoveryOwner,
		strconv.FormatUint(previous.Lease.RecoveryGeneration, 10),
		record.RecoveryOwner,
		strconv.FormatUint(record.RecoveryGeneration, 10),
		strconv.FormatUint(record.FencingGeneration, 10),
		strconv.FormatUint(record.JournalSequence, 10),
		record.RecordDigest,
		string(record.State),
		protocol.IsTerminal(record.State),
		previous.ProjectionVersion+1,
		strconv.FormatUint(previous.FencingGeneration, 10),
		strconv.FormatUint(previous.LatestSequence, 10),
		previous.LatestDigest,
		previous.ProjectionVersion,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("operation takeover update affected %d rows", rows)
	}
	return nil
}

func insertLeaseTakeoverEvent(ctx context.Context, tx *sql.Tx, event protocol.LeaseTakeoverEvent) error {
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_lease_takeovers (
    operation_id,
    takeover_id,
    attempt_id,
    protocol_epoch,
    previous_owner,
    new_owner,
    takeover_reason,
    previous_recovery_generation,
    new_recovery_generation,
    previous_fencing_generation,
    new_fencing_generation,
    journal_sequence,
    previous_digest,
    event_digest
)
VALUES (
    $1, $2, $3, $4::numeric, $5, $6, $7,
    $8::numeric, $9::numeric, $10::numeric, $11::numeric,
    $12::numeric, $13, $14
)`,
		event.OperationID,
		event.TakeoverID,
		event.AttemptID,
		event.ProtocolEpochText,
		event.PreviousOwner,
		event.NewOwner,
		event.TakeoverReason,
		strconv.FormatUint(event.PreviousRecoveryGeneration, 10),
		strconv.FormatUint(event.NewRecoveryGeneration, 10),
		strconv.FormatUint(event.PreviousFencingGeneration, 10),
		strconv.FormatUint(event.NewFencingGeneration, 10),
		strconv.FormatUint(event.JournalSequence, 10),
		event.PreviousDigest,
		event.EventDigest,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("lease takeover event insert affected %d rows", rows)
	}
	return nil
}

func insertTakeoverIdempotency(ctx context.Context, tx *sql.Tx, norm normalizedTakeoverRequest, record protocol.Record) error {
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
		t9CommandScope,
		norm.commandKey,
		norm.transactionID,
		norm.payloadDigest,
		string(Committed),
		record.Identity.OperationID,
		strconv.FormatUint(record.JournalSequence, 10),
		record.RecordDigest,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("takeover idempotency outcome insert affected %d rows", rows)
	}
	return nil
}

type takeoverExecutor struct {
	commit       func(*sql.Tx) error
	beforeCommit func(*sql.Tx) error
}

var defaultTakeoverExecutor = takeoverExecutor{
	commit: func(tx *sql.Tx) error { return tx.Commit() },
}

// Takeover executes T9: exact predecessor CAS against durable ownership,
// canonical LEASE_TAKEOVER publication, authority/projection update,
// canonical-mirror takeover event insertion, global sequence/tip update, and
// idempotency outcome in one atomic serializable transaction.
func Takeover(ctx context.Context, db *sql.DB, req TakeoverRequest) (TakeoverResult, error) {
	norm, err := normalizeTakeoverRequest(req)
	if err != nil {
		return TakeoverResult{Outcome: NotCommitted}, err
	}
	return takeoverWithExecutor(ctx, db, norm, defaultTakeoverExecutor)
}

func takeoverWithExecutor(ctx context.Context, db *sql.DB, norm normalizedTakeoverRequest, exec takeoverExecutor) (TakeoverResult, error) {
	if exec.commit == nil {
		exec.commit = defaultTakeoverExecutor.commit
	}
	var lastErr error
	for attempt := 0; attempt < t1MaxSerializationAttempts; attempt++ {
		result, outcome, err, retry := takeoverOnce(ctx, db, norm, exec)
		result.Outcome = outcome
		if retry {
			lastErr = err
			continue
		}
		if outcome == NotCommitted && sqlStateOf(err) == "23505" {
			resolved, resolveErr := ResolveTakeover(ctx, db, norm.req)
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
				return resolved, err
			}
		}
		return result, err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("postgres: T9 serialization attempts exhausted")
	}
	return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("postgres: T9 serialization retries exhausted: %w", lastErr)
}

func takeoverOnce(ctx context.Context, db *sql.DB, norm normalizedTakeoverRequest, exec takeoverExecutor) (TakeoverResult, CommitOutcome, error, bool) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: false})
	if err != nil {
		return TakeoverResult{}, Unknown, fmt.Errorf("postgres: begin T9 transaction: %w", err), false
	}
	finished := false
	defer func() {
		if !finished {
			_ = tx.Rollback()
		}
	}()

	abort := func(cause error, outcome CommitOutcome) (TakeoverResult, CommitOutcome, error, bool) {
		rbErr := tx.Rollback()
		finished = true
		if rbErr != nil {
			return TakeoverResult{}, Unknown, fmt.Errorf("postgres: T9 rollback indeterminate: cause=%v rollback=%v", cause, rbErr), false
		}
		if outcome == NotCommitted {
			state := sqlStateOf(cause)
			retry := state == "40001" || state == "40P01"
			return TakeoverResult{}, outcome, cause, retry
		}
		return TakeoverResult{}, outcome, cause, false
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

	operationID := norm.req.OperationID
	auth, authFound, err := loadOperationAuthority(ctx, tx, operationID)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	creation, creationFound, err := readCreationSet(ctx, tx, operationID)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if authFound != creationFound {
		return abort(corruptf("operation authority and canonical history presence disagree for %s", operationID), CorruptInconsistent)
	}
	if creationFound {
		if err := verifyLoadedTransitionOperation(auth, creation); err != nil {
			return abort(err, CorruptInconsistent)
		}
	}

	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t9CommandScope, norm.commandKey)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if idemFound {
		if idem.OperationID.Valid && idem.OperationID.String != operationID {
			return abort(fmt.Errorf("%w: command key is already bound to another operation", ErrTakeoverConflict), NotCommitted)
		}
		if !creationFound {
			return abort(corruptf("idempotency outcome exists without canonical operation %s", operationID), CorruptInconsistent)
		}
		if idem.Outcome != string(Committed) && idem.Outcome != string(Unknown) {
			return abort(corruptf("invalid persisted T9 idempotency outcome %q for %s", idem.Outcome, operationID), CorruptInconsistent)
		}
		referenced, ok := findRecordByIdempotency(creation.Records, operationID, idem)
		if !ok || referenced.TransitionType != protocol.TransitionLeaseTakeover {
			return abort(corruptf("T9 idempotency outcome references missing/non-takeover canonical record for %s", operationID), CorruptInconsistent)
		}
		if idem.PayloadDigest != norm.payloadDigest {
			if takeoverRecordMatchesRequest(referenced, norm) {
				return abort(corruptf("T9 idempotency payload mismatch for matching takeover %s", operationID), CorruptInconsistent)
			}
			return abort(fmt.Errorf("%w: command key reused with a different takeover payload", ErrTakeoverConflict), NotCommitted)
		}
		if !takeoverRecordMatchesRequest(referenced, norm) {
			return abort(corruptf("T9 idempotency payload matches but referenced takeover differs for %s", operationID), CorruptInconsistent)
		}
		_ = tx.Rollback()
		finished = true
		return TakeoverResult{
			Outcome:  Committed,
			Lease:    protocol.Lease{RecoveryOwner: referenced.RecoveryOwner, RecoveryGeneration: referenced.RecoveryGeneration},
			Record:   referenced,
			Event:    leaseTakeoverEventForRecord(referenced),
			Replayed: true,
		}, Committed, nil, false
	}

	if !creationFound {
		if !authFound {
			return abort(fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, operationID), NotCommitted)
		}
		return abort(corruptf("operation authority exists without canonical history for %s", operationID), CorruptInconsistent)
	}

	req := norm.req
	if req.PreviousOwner == "" || req.PreviousOwner != auth.Lease.RecoveryOwner ||
		req.PreviousRecoveryGeneration == 0 || req.PreviousRecoveryGeneration != auth.Lease.RecoveryGeneration {
		return abort(protocol.ErrStaleOwner, NotCommitted)
	}
	if req.PreviousFencingGeneration == 0 || req.PreviousFencingGeneration != auth.FencingGeneration {
		return abort(protocol.ErrStaleFencing, NotCommitted)
	}
	if req.NewOwner == "" || req.NewOwner == req.PreviousOwner {
		return abort(protocol.ErrLeaseConflict, NotCommitted)
	}
	if auth.Terminal || protocol.IsTerminal(protocol.State(auth.LatestState)) {
		return abort(fmt.Errorf("%w: operation is terminal", protocol.ErrQuarantined), NotCommitted)
	}
	if auth.Lease.RecoveryGeneration == math.MaxUint64 || auth.FencingGeneration == math.MaxUint64 {
		return abort(fmt.Errorf("%w: ownership/fencing generation overflow", protocol.ErrSequenceExhausted), NotCommitted)
	}
	if err := checkExpectedTakeoverHead(req, auth); err != nil {
		return abort(err, NotCommitted)
	}
	if store.highestSequence == math.MaxUint64 || allocator.maximum < store.highestSequence+1 {
		return abort(fmt.Errorf("%w: no capacity for next canonical sequence", protocol.ErrSequenceExhausted), NotCommitted)
	}
	if err := ensureTransactionIDUnused(ctx, tx, norm.transactionID); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, NotCommitted)
	}

	nextSequence := store.highestSequence + 1
	record, event, err := buildTakeoverRecord(auth, creation.Latest, norm, nextSequence)
	if err != nil {
		return abort(err, NotCommitted)
	}

	if err := insertStoredCanonicalRecord(ctx, tx, record); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateOperationTakeover(ctx, tx, auth, record); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertLeaseTakeoverEvent(ctx, tx, event); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateAllocator(ctx, tx, store.highestSequence, record.JournalSequence); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateStoreTip(ctx, tx, store.highestSequence, record); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertTakeoverIdempotency(ctx, tx, norm, record); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}

	if exec.beforeCommit != nil {
		if err := exec.beforeCommit(tx); err != nil {
			return abort(fmt.Errorf("postgres: T9 pre-commit failure: %w", err), NotCommitted)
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
		return TakeoverResult{}, classified, fmt.Errorf("postgres: T9 commit outcome: %w", err), retry
	}
	finished = true
	return TakeoverResult{
		Outcome: Committed,
		Lease:   protocol.Lease{RecoveryOwner: record.RecoveryOwner, RecoveryGeneration: record.RecoveryGeneration},
		Record:  record,
		Event:   event,
	}, Committed, nil, false
}

// ResolveTakeover performs a read-only consistent-snapshot resolution after
// UNKNOWN or replay. A complete matching canonical takeover/mirror/current
// authority resolves COMMITTED; proven absence at the expected predecessor
// resolves NOT_COMMITTED; partial/mixed/corrupt state is CORRUPT_INCONSISTENT;
// unresolved/advanced state remains UNKNOWN.
func ResolveTakeover(ctx context.Context, db *sql.DB, req TakeoverRequest) (TakeoverResult, error) {
	norm, err := normalizeTakeoverRequest(req)
	if err != nil {
		return TakeoverResult{Outcome: NotCommitted}, err
	}
	operationID := norm.req.OperationID

	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return TakeoverResult{Outcome: Unknown}, fmt.Errorf("postgres: begin T9 resolution read: %w", err)
	}
	defer tx.Rollback()

	store, err := loadStoreState(ctx, tx, false)
	if err != nil {
		return TakeoverResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if store.schemaVersion != supportedStoreSchemaVersion {
		return TakeoverResult{Outcome: CorruptInconsistent}, fmt.Errorf("%w: %d", ErrUnsupportedSchema, store.schemaVersion)
	}
	allocator, err := loadAllocatorState(ctx, tx, false)
	if err != nil {
		return TakeoverResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		return TakeoverResult{Outcome: classifyResolutionReadError(err)}, err
	}

	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t9CommandScope, norm.commandKey)
	if err != nil {
		return TakeoverResult{Outcome: classifyResolutionReadError(err)}, err
	}
	auth, authFound, err := loadOperationAuthority(ctx, tx, operationID)
	if err != nil {
		return TakeoverResult{Outcome: classifyResolutionReadError(err)}, err
	}
	creation, creationFound, err := readCreationSet(ctx, tx, operationID)
	if err != nil {
		return TakeoverResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if authFound != creationFound {
		return TakeoverResult{Outcome: CorruptInconsistent}, corruptf("operation authority and canonical history presence disagree for %s", operationID)
	}
	if creationFound {
		if err := verifyLoadedTransitionOperation(auth, creation); err != nil {
			return TakeoverResult{Outcome: CorruptInconsistent}, err
		}
	}

	if idemFound {
		if idem.OperationID.Valid && idem.OperationID.String != operationID {
			return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key is already bound to another operation", ErrTakeoverConflict)
		}
		if !creationFound {
			return TakeoverResult{Outcome: CorruptInconsistent}, corruptf("idempotency outcome exists without canonical operation %s", operationID)
		}
		if idem.Outcome != string(Committed) && idem.Outcome != string(Unknown) {
			return TakeoverResult{Outcome: CorruptInconsistent}, corruptf("invalid persisted T9 idempotency outcome %q for %s", idem.Outcome, operationID)
		}
		referenced, ok := findRecordByIdempotency(creation.Records, operationID, idem)
		if !ok || referenced.TransitionType != protocol.TransitionLeaseTakeover {
			return TakeoverResult{Outcome: CorruptInconsistent}, corruptf("T9 idempotency outcome references missing/non-takeover canonical record for %s", operationID)
		}
		if idem.PayloadDigest != norm.payloadDigest {
			if takeoverRecordMatchesRequest(referenced, norm) {
				return TakeoverResult{Outcome: CorruptInconsistent}, corruptf("T9 idempotency payload mismatch for matching takeover %s", operationID)
			}
			return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key reused with a different takeover payload", ErrTakeoverConflict)
		}
		if !takeoverRecordMatchesRequest(referenced, norm) {
			return TakeoverResult{Outcome: CorruptInconsistent}, corruptf("T9 idempotency payload matches but referenced takeover differs for %s", operationID)
		}
		return TakeoverResult{
			Outcome:  Committed,
			Lease:    protocol.Lease{RecoveryOwner: referenced.RecoveryOwner, RecoveryGeneration: referenced.RecoveryGeneration},
			Record:   referenced,
			Event:    leaseTakeoverEventForRecord(referenced),
			Replayed: true,
		}, nil
	}

	if !creationFound {
		if store.halted {
			return TakeoverResult{Outcome: NotCommitted}, ErrStoreHalted
		}
		return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, operationID)
	}

	for _, record := range creation.Records {
		if takeoverRecordMatchesRequest(record, norm) {
			return TakeoverResult{
				Outcome:  Committed,
				Lease:    protocol.Lease{RecoveryOwner: record.RecoveryOwner, RecoveryGeneration: record.RecoveryGeneration},
				Record:   record,
				Event:    leaseTakeoverEventForRecord(record),
				Replayed: true,
			}, nil
		}
	}

	// If another takeover from the same predecessor already exists, this
	// request cannot have committed; return the deterministic pre-commit
	// rejection rather than retrying with stale authority.
	for _, record := range creation.Records {
		if record.TransitionType != protocol.TransitionLeaseTakeover ||
			record.PreviousOwner != norm.req.PreviousOwner ||
			record.PreviousRecoveryGeneration != norm.req.PreviousRecoveryGeneration ||
			record.PreviousFencingGeneration != norm.req.PreviousFencingGeneration {
			continue
		}
		if record.RecoveryOwner == norm.req.NewOwner {
			return TakeoverResult{Outcome: NotCommitted}, ErrStaleHead
		}
		return TakeoverResult{Outcome: NotCommitted}, protocol.ErrStaleOwner
	}

	if norm.req.PreviousOwner == "" || norm.req.PreviousOwner != auth.Lease.RecoveryOwner ||
		norm.req.PreviousRecoveryGeneration == 0 || norm.req.PreviousRecoveryGeneration != auth.Lease.RecoveryGeneration {
		return TakeoverResult{Outcome: Unknown}, protocol.ErrStaleOwner
	}
	if norm.req.PreviousFencingGeneration == 0 || norm.req.PreviousFencingGeneration != auth.FencingGeneration {
		return TakeoverResult{Outcome: Unknown}, protocol.ErrStaleFencing
	}
	if err := checkExpectedTakeoverHead(norm.req, auth); err != nil {
		return TakeoverResult{Outcome: Unknown}, err
	}
	if norm.req.NewOwner == "" || norm.req.NewOwner == norm.req.PreviousOwner {
		return TakeoverResult{Outcome: NotCommitted}, protocol.ErrLeaseConflict
	}
	if auth.Terminal || protocol.IsTerminal(protocol.State(auth.LatestState)) {
		return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("%w: operation is terminal", protocol.ErrQuarantined)
	}
	if auth.Lease.RecoveryGeneration == math.MaxUint64 || auth.FencingGeneration == math.MaxUint64 {
		return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("%w: ownership/fencing generation overflow", protocol.ErrSequenceExhausted)
	}
	if store.highestSequence == math.MaxUint64 || allocator.maximum < store.highestSequence+1 {
		return TakeoverResult{Outcome: NotCommitted}, fmt.Errorf("%w: no capacity for next canonical sequence", protocol.ErrSequenceExhausted)
	}
	if store.halted {
		return TakeoverResult{Outcome: NotCommitted}, ErrStoreHalted
	}
	return TakeoverResult{Outcome: NotCommitted}, nil
}
