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

const t2CommandScope = "T2_CANONICAL_TRANSITION"

var (
	// ErrSensitiveTransition reports that a caller attempted a transition that
	// requires its dedicated journal-owned transaction or side-record authority.
	ErrSensitiveTransition = errors.New("postgres: sensitive canonical transition requires its domain transaction")
	// ErrTransitionConflict reports reuse of a command key or transition identity
	// for a conflicting canonical payload.
	ErrTransitionConflict = errors.New("postgres: conflicting canonical transition")
	// ErrStaleHead reports that an explicit expected canonical head does not
	// match the transaction's authoritative operation head.
	ErrStaleHead = errors.New("postgres: expected canonical head does not match")
)

// AppendTransitionRequest is the T2 ordinary canonical transition request. The
// journal derives PriorState (when empty), JournalSequence, PreviousDigest, and
// RecordDigest inside the transaction; an unsigned proposal must leave the
// journal-derived fields empty. A fully signed proposal is accepted for exact
// duplicate detection and canonical validation, but never as authority for
// sequence or chain fields.
type AppendTransitionRequest struct {
	Record               protocol.Record
	ExpectedHeadSequence uint64
	ExpectedHeadDigest   string
	CommandKey           string
	TransactionID        string
}

// AppendTransitionResult carries the T2 outcome and, when committed, the
// committed canonical transition record.
type AppendTransitionResult struct {
	Outcome  CommitOutcome
	Record   protocol.Record
	Replayed bool
}

type normalizedTransitionRequest struct {
	req           AppendTransitionRequest
	payloadDigest string
	commandKey    string
	transactionID string
}

func sensitiveTransitionError(cause error, detail string) error {
	return fmt.Errorf("%w: %w: %s", ErrSensitiveTransition, cause, detail)
}

func transitionTypeForCanonicalState(state protocol.State) (protocol.TransitionType, bool) {
	switch state {
	case protocol.StatePrepared:
		return protocol.TransitionOperationCreated, true
	case protocol.StateIntentDurable:
		return protocol.TransitionIntentDurable, true
	case protocol.StateTPMAdvancementRequested:
		return protocol.TransitionCounterAdvancementRequested, true
	case protocol.StateTPMAdvancementConfirmed:
		return protocol.TransitionCounterAdvancementConfirmed, true
	case protocol.StateEffectAuthorized:
		return protocol.TransitionEffectAuthorized, true
	case protocol.StateEffectStarted:
		return protocol.TransitionEffectStarted, true
	case protocol.StateEffectObserved:
		return protocol.TransitionEffectObserved, true
	case protocol.StateAbsenceProven:
		return protocol.TransitionRetryAuthorized, true
	case protocol.StateReconciliationRequired:
		return protocol.TransitionReconciliationRequired, true
	case protocol.StateCompletionDurable:
		return protocol.TransitionCompletionDurable, true
	case protocol.StateQuarantined:
		return protocol.TransitionQuarantined, true
	default:
		return "", false
	}
}

func rejectSensitiveTargetState(state protocol.State) error {
	switch state {
	case protocol.StateTPMAdvancementRequested, protocol.StateTPMAdvancementConfirmed:
		return sensitiveTransitionError(protocol.ErrCounterRequestConflict, "counter transitions are owned by T8a/T8c/T10")
	case protocol.StateEffectAuthorized, protocol.StateEffectStarted, protocol.StateEffectObserved, protocol.StateCompletionDurable:
		return sensitiveTransitionError(protocol.ErrExecutionAuthorizationInvalid, "execution/effect transitions are owned by T4/T6a/T6b/T10")
	case protocol.StateAbsenceProven:
		return sensitiveTransitionError(protocol.ErrRetryUnauthorized, "absence/retry transitions are owned by T7a/T10")
	default:
		return fmt.Errorf("%w: target state %q is not an ordinary T2 transition", protocol.ErrInvalidTransition, state)
	}
}

func validateOrdinaryTransitionShape(record protocol.Record) error {
	switch record.State {
	case protocol.StateReconciliationRequired, protocol.StateQuarantined:
	default:
		return rejectSensitiveTargetState(record.State)
	}
	expectedType, ok := transitionTypeForCanonicalState(record.State)
	if !ok || record.TransitionType != expectedType {
		return fmt.Errorf("%w: transition type %q does not match state %q", protocol.ErrInvalidTransition, record.TransitionType, record.State)
	}
	if record.EvidenceAssurance != protocol.AssuranceModelOnly {
		return fmt.Errorf("%w: T2 accepts only MODEL_ONLY assurance", protocol.ErrEvidenceInvalid)
	}
	if record.CounterRequestID != "" {
		return sensitiveTransitionError(protocol.ErrCounterRequestConflict, "T2 cannot bind an unchecked counter request")
	}
	if record.ExecutionAuthorizationID != "" {
		return sensitiveTransitionError(protocol.ErrExecutionAuthorizationInvalid, "T2 cannot bind an unchecked execution authorization")
	}
	if record.RetryAuthorizationID != "" {
		return sensitiveTransitionError(protocol.ErrRetryUnauthorized, "T2 cannot bind an unchecked retry authorization")
	}
	if record.TakeoverID != "" || record.PreviousOwner != "" || record.PreviousRecoveryGeneration != 0 || record.PreviousFencingGeneration != 0 {
		return fmt.Errorf("%w: takeover fields require T9", protocol.ErrInvalidTransition)
	}
	if record.EvidenceID != "" || record.ObservationType != "" || record.Evidence != (protocol.Evidence{}) {
		return fmt.Errorf("%w: structured evidence references require their owning transaction", protocol.ErrInvalidTransition)
	}
	return nil
}

// validateOrdinaryPrestate limits T2 to the non-sensitive state graph that can
// exist without unimplemented side-record transactions. Operations at other
// states require their owning transactions (takeover, authorization, evidence,
// retry, counter, or quarantine side rows) and fail closed here rather than
// publish an incomplete write set.
func validateOrdinaryPrestate(state protocol.State) error {
	switch state {
	case protocol.StateIntentDurable, protocol.StateReconciliationRequired:
		return nil
	default:
		return fmt.Errorf("%w: T2 cannot transition from state %q without its owning side-record transaction", protocol.ErrInvalidTransition, state)
	}
}

func transitionPayloadDigest(req AppendTransitionRequest) string {
	r := req.Record
	r.JournalSequence = 0
	r.PreviousDigest = ""
	r.RecordDigest = ""
	b := []byte("APEX_T2_CANONICAL_TRANSITION_V1")
	payload := EncodeCanonicalRecord(r)
	b = appendUint64(b, uint64(len(payload)))
	b = append(b, payload...)
	b = appendUint64(b, req.ExpectedHeadSequence)
	b = appendUint64(b, uint64(len(req.ExpectedHeadDigest)))
	b = append(b, req.ExpectedHeadDigest...)
	return canonicalPayloadSHA256(b)
}

func normalizeTransitionRequest(req AppendTransitionRequest) (normalizedTransitionRequest, error) {
	r := req.Record
	if r.EvidenceAssurance == "" {
		r.EvidenceAssurance = protocol.AssuranceModelOnly
	}
	if r.TransitionType == "" {
		if inferred, ok := transitionTypeForCanonicalState(r.State); ok {
			r.TransitionType = inferred
		}
	}
	if err := r.Identity.Validate(); err != nil {
		return normalizedTransitionRequest{}, err
	}
	if r.FencingGeneration == 0 {
		r.FencingGeneration = r.Identity.FencingGeneration
	}
	if r.RecoveryOwner == "" || r.RecoveryGeneration == 0 || r.FencingGeneration == 0 {
		return normalizedTransitionRequest{}, protocol.ErrStaleOwner
	}
	if r.Identity.FencingGeneration != r.FencingGeneration {
		return normalizedTransitionRequest{}, protocol.ErrStaleFencing
	}
	if r.RecordDigest == "" {
		if r.JournalSequence != 0 {
			return normalizedTransitionRequest{}, fmt.Errorf("%w: unsigned transition must not supply JournalSequence", protocol.ErrPreviousDigestMismatch)
		}
		if r.PreviousDigest != "" {
			return normalizedTransitionRequest{}, fmt.Errorf("%w: unsigned transition must not supply PreviousDigest", protocol.ErrPreviousDigestMismatch)
		}
	} else {
		if !isLowerHexDigest(r.RecordDigest) {
			return normalizedTransitionRequest{}, fmt.Errorf("%w: malformed RecordDigest", protocol.ErrDigestMismatch)
		}
		if !isLowerHexDigest(r.PreviousDigest) || r.JournalSequence == 0 {
			return normalizedTransitionRequest{}, fmt.Errorf("%w: signed transition must carry complete journal link fields", protocol.ErrPreviousDigestMismatch)
		}
	}
	if req.ExpectedHeadDigest != "" && !isLowerHexDigest(req.ExpectedHeadDigest) {
		return normalizedTransitionRequest{}, fmt.Errorf("%w: malformed expected head digest", ErrStaleHead)
	}
	if req.CommandKey != "" && strings.TrimSpace(req.CommandKey) == "" {
		return normalizedTransitionRequest{}, fmt.Errorf("postgres: T2 command key cannot be whitespace-only")
	}
	if req.TransactionID != "" && strings.TrimSpace(req.TransactionID) == "" {
		return normalizedTransitionRequest{}, fmt.Errorf("postgres: T2 transaction ID cannot be whitespace-only")
	}
	if err := validateOrdinaryTransitionShape(r); err != nil {
		return normalizedTransitionRequest{}, err
	}
	if err := r.Validate(); err != nil {
		return normalizedTransitionRequest{}, err
	}
	req.Record = r
	digest := transitionPayloadDigest(req)
	commandKey := req.CommandKey
	if commandKey == "" {
		commandKey = req.Record.Identity.OperationID + ":" + digest
	}
	transactionID := req.TransactionID
	if transactionID == "" {
		transactionID = t2CommandScope + ":" + commandKey
	}
	return normalizedTransitionRequest{
		req:           req,
		payloadDigest: digest,
		commandKey:    commandKey,
		transactionID: transactionID,
	}, nil
}

func canonicalTransitionPayloadEqual(a, b protocol.Record) bool {
	a.JournalSequence = 0
	a.PreviousDigest = ""
	a.RecordDigest = ""
	b.JournalSequence = 0
	b.PreviousDigest = ""
	b.RecordDigest = ""
	return a == b
}

func canonicalTransitionPayloadEqualIgnoringPrior(a, b protocol.Record) bool {
	a.PriorState = ""
	b.PriorState = ""
	return canonicalTransitionPayloadEqual(a, b)
}

func transitionRecordMatchesRequest(existing protocol.Record, norm normalizedTransitionRequest) bool {
	requested := norm.req.Record
	if requested.RecordDigest != "" {
		return existing == requested
	}
	if requested.PriorState != "" {
		return existing.PriorState == requested.PriorState && canonicalTransitionPayloadEqual(existing, requested)
	}
	return canonicalTransitionPayloadEqualIgnoringPrior(existing, requested)
}

func buildNextCanonicalTransition(proposal protocol.Record, latest protocol.Record, nextSequence uint64) protocol.Record {
	record := proposal
	if record.PriorState == "" {
		record.PriorState = latest.State
	}
	record.JournalSequence = nextSequence
	record.PreviousDigest = latest.RecordDigest
	record.RecordDigest = record.Digest()
	return record
}

func verifyLoadedTransitionOperation(auth operationAuthority, creation OperationCreationRecords) error {
	latest := creation.Latest
	if auth.Identity != latest.Identity ||
		auth.FencingGeneration != latest.FencingGeneration ||
		auth.Lease.RecoveryOwner != latest.RecoveryOwner ||
		auth.Lease.RecoveryGeneration != latest.RecoveryGeneration ||
		auth.CounterGeneration != latest.CounterGeneration {
		return corruptf("operation %s authority identity/lease/fencing/counter disagrees with canonical head", creation.OperationID)
	}
	return nil
}

func validateTransitionAuthority(record protocol.Record, auth operationAuthority) error {
	if record.FencingGeneration != auth.FencingGeneration || record.Identity.FencingGeneration != auth.FencingGeneration {
		return protocol.ErrStaleFencing
	}
	if record.Identity != auth.Identity {
		return protocol.ErrIdentityConflict
	}
	if record.RecoveryOwner != auth.Lease.RecoveryOwner || record.RecoveryGeneration != auth.Lease.RecoveryGeneration {
		return protocol.ErrStaleOwner
	}
	return nil
}

func checkExpectedTransitionHead(req AppendTransitionRequest, auth operationAuthority) error {
	if req.ExpectedHeadSequence != 0 && req.ExpectedHeadSequence != auth.LatestSequence {
		return fmt.Errorf("%w: sequence %d, authoritative head %d", ErrStaleHead, req.ExpectedHeadSequence, auth.LatestSequence)
	}
	if req.ExpectedHeadDigest != "" && req.ExpectedHeadDigest != auth.LatestDigest {
		return fmt.Errorf("%w: digest does not match authoritative head", ErrStaleHead)
	}
	return nil
}

func findExactSignedTransition(history []protocol.Record, candidate protocol.Record) (protocol.Record, bool) {
	for _, record := range history {
		if record == candidate {
			return record, true
		}
	}
	return protocol.Record{}, false
}

func findDuplicateUnsignedTransition(history []protocol.Record, candidate protocol.Record, currentPrior protocol.State) (protocol.Record, bool, error) {
	expected := candidate
	if expected.PriorState == "" {
		expected.PriorState = currentPrior
	}
	var matches []protocol.Record
	for _, record := range history {
		if canonicalTransitionPayloadEqual(record, expected) {
			matches = append(matches, record)
		}
	}
	if len(matches) == 1 {
		return matches[0], true, nil
	}
	if len(matches) > 1 {
		return protocol.Record{}, false, fmt.Errorf("%w: ambiguous duplicate canonical payload for operation %s", ErrTransitionConflict, candidate.Identity.OperationID)
	}
	return protocol.Record{}, false, nil
}

func hasConflictingTransition(history []protocol.Record, candidate protocol.Record, prior protocol.State) bool {
	expected := candidate
	expected.PriorState = prior
	for _, record := range history {
		if record.Identity != expected.Identity ||
			record.TransitionType != expected.TransitionType ||
			record.State != expected.State ||
			record.PriorState != prior {
			continue
		}
		if !canonicalTransitionPayloadEqual(record, expected) {
			return true
		}
	}
	return false
}

func transitionIdempotencyMatchesRecord(idem idempotencyRecord, operationID string, record protocol.Record) bool {
	if !idem.OperationID.Valid || idem.OperationID.String != operationID {
		return false
	}
	if !idem.JournalSequence.Valid || idem.JournalSequence.String != strconv.FormatUint(record.JournalSequence, 10) {
		return false
	}
	if !idem.RecordDigest.Valid || idem.RecordDigest.String != record.RecordDigest {
		return false
	}
	return true
}

func findRecordByIdempotency(history []protocol.Record, operationID string, idem idempotencyRecord) (protocol.Record, bool) {
	if !idem.OperationID.Valid || idem.OperationID.String != operationID ||
		!idem.JournalSequence.Valid || !idem.RecordDigest.Valid {
		return protocol.Record{}, false
	}
	seq, err := strconv.ParseUint(idem.JournalSequence.String, 10, 64)
	if err != nil || !isLowerHexDigest(idem.RecordDigest.String) {
		return protocol.Record{}, false
	}
	for _, record := range history {
		if record.JournalSequence == seq && record.RecordDigest == idem.RecordDigest.String {
			return record, true
		}
	}
	return protocol.Record{}, false
}

func updateOperationHead(ctx context.Context, tx *sql.Tx, previous operationAuthority, record protocol.Record) error {
	result, err := tx.ExecContext(ctx, `
UPDATE apex_operations
SET latest_sequence = $4::numeric,
    latest_digest = $5,
    latest_state = $6,
    terminal = $7,
    projection_version = $8,
    updated_at = clock_timestamp()
WHERE operation_id = $1
  AND latest_sequence = $2::numeric
  AND latest_digest = $3
  AND projection_version = $9
  AND projection_current = TRUE`,
		previous.Identity.OperationID,
		strconv.FormatUint(previous.LatestSequence, 10),
		previous.LatestDigest,
		strconv.FormatUint(record.JournalSequence, 10),
		record.RecordDigest,
		string(record.State),
		protocol.IsTerminal(record.State),
		previous.ProjectionVersion+1,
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
		return corruptf("operation head update affected %d rows", rows)
	}
	return nil
}

func insertTransitionIdempotency(ctx context.Context, tx *sql.Tx, norm normalizedTransitionRequest, record protocol.Record) error {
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
		t2CommandScope,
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
		return corruptf("transition idempotency outcome insert affected %d rows", rows)
	}
	return nil
}

type transitionExecutor struct {
	commit       func(*sql.Tx) error
	beforeCommit func(*sql.Tx) error
}

var defaultTransitionExecutor = transitionExecutor{
	commit: func(tx *sql.Tx) error { return tx.Commit() },
}

// AppendTransition executes T2 for the currently independent non-sensitive
// canonical transitions (ReconciliationRequired and Quarantined). Sensitive
// transitions are rejected fail-closed until their owning transactions provide
// the required side-record authority. The canonical record, operation head
// projection, global sequence/tip, and idempotency outcome commit atomically.
func AppendTransition(ctx context.Context, db *sql.DB, req AppendTransitionRequest) (AppendTransitionResult, error) {
	norm, err := normalizeTransitionRequest(req)
	if err != nil {
		return AppendTransitionResult{Outcome: NotCommitted}, err
	}
	return appendTransitionWithExecutor(ctx, db, norm, defaultTransitionExecutor)
}

func appendTransitionWithExecutor(ctx context.Context, db *sql.DB, norm normalizedTransitionRequest, exec transitionExecutor) (AppendTransitionResult, error) {
	if exec.commit == nil {
		exec.commit = defaultTransitionExecutor.commit
	}
	var lastErr error
	for attempt := 0; attempt < t1MaxSerializationAttempts; attempt++ {
		result, outcome, err, retry := appendTransitionOnce(ctx, db, norm, exec)
		result.Outcome = outcome
		if retry {
			lastErr = err
			continue
		}
		if outcome == NotCommitted && sqlStateOf(err) == "23505" {
			resolved, resolveErr := ResolveTransition(ctx, db, norm.req)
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
				return AppendTransitionResult{Outcome: NotCommitted}, err
			}
		}
		return result, err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("postgres: T2 serialization attempts exhausted")
	}
	return AppendTransitionResult{Outcome: NotCommitted}, fmt.Errorf("postgres: T2 serialization retries exhausted: %w", lastErr)
}

func appendTransitionOnce(ctx context.Context, db *sql.DB, norm normalizedTransitionRequest, exec transitionExecutor) (AppendTransitionResult, CommitOutcome, error, bool) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: false})
	if err != nil {
		return AppendTransitionResult{}, Unknown, fmt.Errorf("postgres: begin T2 transaction: %w", err), false
	}
	finished := false
	defer func() {
		if !finished {
			_ = tx.Rollback()
		}
	}()

	abort := func(cause error, outcome CommitOutcome) (AppendTransitionResult, CommitOutcome, error, bool) {
		rbErr := tx.Rollback()
		finished = true
		if rbErr != nil {
			return AppendTransitionResult{}, Unknown, fmt.Errorf("postgres: T2 rollback indeterminate: cause=%v rollback=%v", cause, rbErr), false
		}
		if outcome == NotCommitted {
			state := sqlStateOf(cause)
			retry := state == "40001" || state == "40P01"
			return AppendTransitionResult{}, outcome, cause, retry
		}
		return AppendTransitionResult{}, outcome, cause, false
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

	operationID := norm.req.Record.Identity.OperationID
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

	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t2CommandScope, norm.commandKey)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if idemFound {
		if !creationFound {
			if idem.OperationID.Valid && idem.OperationID.String != operationID {
				return abort(fmt.Errorf("%w: command key is already bound to another operation", ErrTransitionConflict), NotCommitted)
			}
			return abort(corruptf("idempotency outcome exists without canonical operation %s", operationID), CorruptInconsistent)
		}
		if idem.OperationID.Valid && idem.OperationID.String != operationID {
			return abort(fmt.Errorf("%w: command key is already bound to another operation", ErrTransitionConflict), NotCommitted)
		}
		if idem.Outcome != string(Committed) && idem.Outcome != string(Unknown) {
			return abort(corruptf("invalid persisted T2 idempotency outcome %q for %s", idem.Outcome, operationID), CorruptInconsistent)
		}
		referenced, ok := findRecordByIdempotency(creation.Records, operationID, idem)
		if !ok {
			return abort(corruptf("T2 idempotency outcome references missing canonical record for %s", operationID), CorruptInconsistent)
		}
		if idem.PayloadDigest != norm.payloadDigest {
			if transitionRecordMatchesRequest(referenced, norm) {
				return abort(corruptf("T2 idempotency payload mismatch for matching transition %s", operationID), CorruptInconsistent)
			}
			return abort(fmt.Errorf("%w: command key reused with a different transition payload", ErrTransitionConflict), NotCommitted)
		}
		if !transitionRecordMatchesRequest(referenced, norm) {
			return abort(corruptf("T2 idempotency payload matches but referenced canonical transition differs for %s", operationID), CorruptInconsistent)
		}
		_ = tx.Rollback()
		finished = true
		return AppendTransitionResult{Outcome: Committed, Record: referenced, Replayed: true}, Committed, nil, false
	}

	if !creationFound {
		if !authFound {
			return abort(fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, operationID), NotCommitted)
		}
		return abort(corruptf("operation authority exists without canonical history for %s", operationID), CorruptInconsistent)
	}

	requested := norm.req.Record
	signed := requested.RecordDigest != ""
	if signed {
		if requested.RecordDigest != requested.Digest() {
			return abort(protocol.ErrDigestMismatch, NotCommitted)
		}
		if duplicate, ok := findExactSignedTransition(creation.Records, requested); ok {
			_ = tx.Rollback()
			finished = true
			return AppendTransitionResult{Outcome: Committed, Record: duplicate, Replayed: true}, Committed, nil, false
		}
	}

	if err := validateTransitionAuthority(requested, auth); err != nil {
		if errors.Is(err, protocol.ErrStaleOwner) || errors.Is(err, protocol.ErrStaleFencing) || errors.Is(err, protocol.ErrIdentityConflict) {
			return abort(err, NotCommitted)
		}
		return abort(err, ClassifyCommitError(err))
	}

	var duplicate protocol.Record
	var duplicateFound bool
	if !signed {
		if requested.PriorState != "" && requested.PriorState != protocol.State(auth.LatestState) {
			return abort(protocol.ErrPriorStateConflict, NotCommitted)
		}
		var findErr error
		duplicate, duplicateFound, findErr = findDuplicateUnsignedTransition(creation.Records, requested, protocol.State(auth.LatestState))
		if findErr != nil {
			return abort(findErr, NotCommitted)
		}
	}
	if duplicateFound {
		_ = tx.Rollback()
		finished = true
		return AppendTransitionResult{Outcome: Committed, Record: duplicate, Replayed: true}, Committed, nil, false
	}

	if err := checkExpectedTransitionHead(norm.req, auth); err != nil {
		return abort(err, NotCommitted)
	}
	if auth.Terminal || protocol.IsTerminal(protocol.State(auth.LatestState)) {
		return abort(fmt.Errorf("%w: %w: operation is terminal", protocol.ErrInvalidTransition, protocol.ErrQuarantined), NotCommitted)
	}
	if err := validateOrdinaryPrestate(protocol.State(auth.LatestState)); err != nil {
		return abort(err, NotCommitted)
	}
	if requested.PriorState != "" && requested.PriorState != protocol.State(auth.LatestState) {
		return abort(protocol.ErrPriorStateConflict, NotCommitted)
	}
	if requested.PriorState == "" {
		requested.PriorState = protocol.State(auth.LatestState)
	}
	if hasConflictingTransition(creation.Records, requested, requested.PriorState) {
		return abort(fmt.Errorf("%w: same operation/transition/prior state already has a different canonical payload", ErrTransitionConflict), NotCommitted)
	}
	if requested.ExecutionAttempt != creation.Latest.ExecutionAttempt || requested.ExecutionCount != creation.Latest.ExecutionCount {
		return abort(fmt.Errorf("%w: execution attempt/count must match canonical head for an ordinary transition", protocol.ErrInvalidTransition), NotCommitted)
	}
	if requested.CounterGeneration != auth.CounterGeneration {
		return abort(protocol.ErrCounterMismatch, NotCommitted)
	}
	if err := requested.Validate(); err != nil {
		return abort(err, NotCommitted)
	}
	if err := protocol.ValidateTransition(protocol.State(auth.LatestState), requested.State); err != nil {
		return abort(err, NotCommitted)
	}
	if store.highestSequence == math.MaxUint64 || allocator.maximum < store.highestSequence+1 {
		return abort(fmt.Errorf("%w: no capacity for next canonical sequence", protocol.ErrSequenceExhausted), NotCommitted)
	}
	nextSequence := store.highestSequence + 1
	candidate := buildNextCanonicalTransition(requested, creation.Latest, nextSequence)
	if signed {
		if requested.JournalSequence != nextSequence || requested.PreviousDigest != creation.Latest.RecordDigest {
			return abort(protocol.ErrPreviousDigestMismatch, NotCommitted)
		}
		if requested.RecordDigest != candidate.RecordDigest {
			return abort(protocol.ErrDigestMismatch, NotCommitted)
		}
	}
	if err := ensureTransactionIDUnused(ctx, tx, norm.transactionID); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, NotCommitted)
	}

	if err := insertStoredCanonicalRecord(ctx, tx, candidate); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateOperationHead(ctx, tx, auth, candidate); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateAllocator(ctx, tx, store.highestSequence, candidate.JournalSequence); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateStoreTip(ctx, tx, store.highestSequence, candidate); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertTransitionIdempotency(ctx, tx, norm, candidate); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}

	if exec.beforeCommit != nil {
		if err := exec.beforeCommit(tx); err != nil {
			return abort(fmt.Errorf("postgres: T2 pre-commit failure: %w", err), NotCommitted)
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
		return AppendTransitionResult{}, classified, fmt.Errorf("postgres: T2 commit outcome: %w", err), retry
	}
	finished = true
	return AppendTransitionResult{Outcome: Committed, Record: candidate}, Committed, nil, false
}

// ResolveTransition performs a read-only consistent-snapshot resolution after
// UNKNOWN or replay. A complete matching canonical transition plus verified
// head/global state yields COMMITTED; proven absence yields NOT_COMMITTED;
// partial/mixed/corrupt state yields CORRUPT_INCONSISTENT; unavailable reads
// remain UNKNOWN.
func ResolveTransition(ctx context.Context, db *sql.DB, req AppendTransitionRequest) (AppendTransitionResult, error) {
	norm, err := normalizeTransitionRequest(req)
	if err != nil {
		return AppendTransitionResult{Outcome: NotCommitted}, err
	}
	operationID := norm.req.Record.Identity.OperationID

	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return AppendTransitionResult{Outcome: Unknown}, fmt.Errorf("postgres: begin T2 resolution read: %w", err)
	}
	defer tx.Rollback()

	store, err := loadStoreState(ctx, tx, false)
	if err != nil {
		return AppendTransitionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if store.schemaVersion != supportedStoreSchemaVersion {
		return AppendTransitionResult{Outcome: CorruptInconsistent}, fmt.Errorf("%w: %d", ErrUnsupportedSchema, store.schemaVersion)
	}
	allocator, err := loadAllocatorState(ctx, tx, false)
	if err != nil {
		return AppendTransitionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		return AppendTransitionResult{Outcome: classifyResolutionReadError(err)}, err
	}

	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t2CommandScope, norm.commandKey)
	if err != nil {
		return AppendTransitionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	auth, authFound, err := loadOperationAuthority(ctx, tx, operationID)
	if err != nil {
		return AppendTransitionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	creation, creationFound, err := readCreationSet(ctx, tx, operationID)
	if err != nil {
		return AppendTransitionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if authFound != creationFound {
		return AppendTransitionResult{Outcome: CorruptInconsistent}, corruptf("operation authority and canonical history presence disagree for %s", operationID)
	}
	if creationFound {
		if err := verifyLoadedTransitionOperation(auth, creation); err != nil {
			return AppendTransitionResult{Outcome: CorruptInconsistent}, err
		}
	}

	if idemFound {
		if !creationFound {
			if idem.OperationID.Valid && idem.OperationID.String != operationID {
				return AppendTransitionResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key is already bound to another operation", ErrTransitionConflict)
			}
			return AppendTransitionResult{Outcome: CorruptInconsistent}, corruptf("idempotency outcome exists without canonical operation %s", operationID)
		}
		if idem.OperationID.Valid && idem.OperationID.String != operationID {
			return AppendTransitionResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key is already bound to another operation", ErrTransitionConflict)
		}
		if idem.Outcome != string(Committed) && idem.Outcome != string(Unknown) {
			return AppendTransitionResult{Outcome: CorruptInconsistent}, corruptf("invalid persisted T2 idempotency outcome %q for %s", idem.Outcome, operationID)
		}
		referenced, ok := findRecordByIdempotency(creation.Records, operationID, idem)
		if !ok {
			return AppendTransitionResult{Outcome: CorruptInconsistent}, corruptf("T2 idempotency outcome references missing canonical record for %s", operationID)
		}
		if idem.PayloadDigest != norm.payloadDigest {
			if transitionRecordMatchesRequest(referenced, norm) {
				return AppendTransitionResult{Outcome: CorruptInconsistent}, corruptf("T2 idempotency payload mismatch for matching transition %s", operationID)
			}
			return AppendTransitionResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key reused with a different transition payload", ErrTransitionConflict)
		}
		if !transitionRecordMatchesRequest(referenced, norm) {
			return AppendTransitionResult{Outcome: CorruptInconsistent}, corruptf("T2 idempotency payload matches but referenced canonical transition differs for %s", operationID)
		}
		return AppendTransitionResult{Outcome: Committed, Record: referenced, Replayed: true}, nil
	}

	if !creationFound {
		if store.halted {
			return AppendTransitionResult{Outcome: NotCommitted}, ErrStoreHalted
		}
		return AppendTransitionResult{Outcome: NotCommitted}, fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, operationID)
	}

	requested := norm.req.Record
	if requested.RecordDigest != "" {
		if duplicate, ok := findExactSignedTransition(creation.Records, requested); ok {
			return AppendTransitionResult{Outcome: Committed, Record: duplicate, Replayed: true}, nil
		}
	} else {
		if requested.PriorState != "" && requested.PriorState != protocol.State(auth.LatestState) {
			return AppendTransitionResult{Outcome: Unknown}, fmt.Errorf("postgres: canonical head advanced; cannot prove expected prior state for %s", operationID)
		}
		duplicate, ok, findErr := findDuplicateUnsignedTransition(creation.Records, requested, protocol.State(auth.LatestState))
		if findErr != nil {
			return AppendTransitionResult{Outcome: CorruptInconsistent}, findErr
		}
		if ok {
			return AppendTransitionResult{Outcome: Committed, Record: duplicate, Replayed: true}, nil
		}
	}

	if err := checkExpectedTransitionHead(norm.req, auth); err != nil {
		return AppendTransitionResult{Outcome: Unknown}, err
	}
	expectedPrior := requested.PriorState
	if expectedPrior == "" {
		expectedPrior = protocol.State(auth.LatestState)
	}
	if hasConflictingTransition(creation.Records, requested, expectedPrior) {
		return AppendTransitionResult{Outcome: NotCommitted}, fmt.Errorf("%w: same operation/transition/prior state already has a different canonical payload", ErrTransitionConflict)
	}
	return AppendTransitionResult{Outcome: NotCommitted}, nil
}
