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

const t4CommandScope = "T4_FIRST_ATTEMPT_EXECUTION_ADMISSION"

var (
	ErrExecutionAdmissionConflict = errors.New("postgres: conflicting execution admission")
	// ErrUnsupportedLifecycleOperation is returned for retry admission and
	// lifecycle operations intentionally absent from this first-attempt scope.
	ErrUnsupportedLifecycleOperation = errors.New("postgres: unsupported lifecycle operation")
)

// ExecutionAdmissionRequest requests only first-attempt T3/T4 admission.
// Canonical sequence numbers, digests, authorization IDs, and counter values
// are always derived from committed store authority.
type ExecutionAdmissionRequest struct {
	Identity             protocol.OperationIdentity
	Owner                string
	RecoveryGeneration   uint64
	FencingGeneration    uint64
	RetryAuthorizationID string
	ExpectedHeadSequence uint64
	ExpectedHeadDigest   string
	CommandKey           string
	TransactionID        string
}

// ExecutionAuthorizationRecord is the durable T3 authorization row returned
// by T4. It deliberately has no InvocationStarted field (approved D-19 policy).
type ExecutionAuthorizationRecord struct {
	AuthorizationID          string
	Identity                 protocol.OperationIdentity
	ExecutionAttempt         uint64
	Owner                    string
	RecoveryGeneration       uint64
	FencingGeneration        uint64
	RetryAuthorizationID     string
	EffectAuthorizedSequence uint64
	EffectAuthorizedDigest   string
	EffectStartedSequence    uint64
	EffectStartedDigest      string
	Consumed                 bool
	ConsumedJournalSequence  uint64
}

// ExecutionAdmissionResult includes the complete T4 result. T3 issuance is
// represented by Authorization and never commits separately from the records,
// ledger, and projection returned here.
type ExecutionAdmissionResult struct {
	Outcome       CommitOutcome
	Authorization ExecutionAuthorizationRecord
	Authorized    protocol.Record
	Started       protocol.Record
	Ledger        protocol.EffectLedgerEntry
	Replayed      bool
}

type normalizedExecutionAdmission struct {
	req           ExecutionAdmissionRequest
	payloadDigest string
	commandKey    string
	transactionID string
}

func executionAdmissionPayloadDigest(req ExecutionAdmissionRequest) string {
	b := []byte("APEX_T4_FIRST_ATTEMPT_V1")
	fields := []string{
		req.Identity.Digest(),
		req.Owner,
		req.ExpectedHeadDigest,
		req.RetryAuthorizationID,
	}
	for _, field := range fields {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, req.RecoveryGeneration)
	b = appendUint64(b, req.FencingGeneration)
	b = appendUint64(b, req.ExpectedHeadSequence)
	return canonicalPayloadSHA256(b)
}

func normalizeExecutionAdmissionRequest(req ExecutionAdmissionRequest) (normalizedExecutionAdmission, error) {
	if err := req.Identity.Validate(); err != nil {
		return normalizedExecutionAdmission{}, err
	}
	if req.Owner == "" || req.RecoveryGeneration == 0 {
		return normalizedExecutionAdmission{}, protocol.ErrStaleOwner
	}
	if req.FencingGeneration == 0 || req.Identity.FencingGeneration != req.FencingGeneration {
		return normalizedExecutionAdmission{}, protocol.ErrStaleFencing
	}
	if req.RetryAuthorizationID != "" {
		return normalizedExecutionAdmission{}, fmt.Errorf("%w: retry/T7b admission is excluded", ErrUnsupportedLifecycleOperation)
	}
	if req.ExpectedHeadDigest != "" && !isLowerHexDigest(req.ExpectedHeadDigest) {
		return normalizedExecutionAdmission{}, fmt.Errorf("%w: malformed expected head digest", ErrStaleHead)
	}
	if req.CommandKey != "" && strings.TrimSpace(req.CommandKey) == "" {
		return normalizedExecutionAdmission{}, fmt.Errorf("postgres: T4 command key cannot be whitespace-only")
	}
	if req.TransactionID != "" && strings.TrimSpace(req.TransactionID) == "" {
		return normalizedExecutionAdmission{}, fmt.Errorf("postgres: T4 transaction ID cannot be whitespace-only")
	}

	digest := executionAdmissionPayloadDigest(req)
	commandKey := req.CommandKey
	if commandKey == "" {
		commandKey = req.Identity.OperationID + ":" + digest
	}
	transactionID := req.TransactionID
	if transactionID == "" {
		transactionID = t4CommandScope + ":" + commandKey
	}
	return normalizedExecutionAdmission{
		req:           req,
		payloadDigest: digest,
		commandKey:    commandKey,
		transactionID: transactionID,
	}, nil
}

func executionIdentityBindingMatches(stored, canonical protocol.OperationIdentity) bool {
	return stored.AttemptID == canonical.AttemptID && stored.ProtocolEpoch == canonical.ProtocolEpoch &&
		stored.OperationID == canonical.OperationID && stored.ExternalEffectID == canonical.ExternalEffectID &&
		stored.EffectFingerprint == canonical.EffectFingerprint && stored.FencingGeneration == canonical.FencingGeneration
}

func executionAdmissionMatchesRequest(authorized, started protocol.Record, auth ExecutionAuthorizationRecord, norm normalizedExecutionAdmission) bool {
	req := norm.req
	if !executionIdentityBindingMatches(auth.Identity, req.Identity) || auth.Owner != req.Owner ||
		auth.RecoveryGeneration != req.RecoveryGeneration || auth.FencingGeneration != req.FencingGeneration ||
		auth.ExecutionAttempt != 1 || auth.RetryAuthorizationID != "" || auth.Consumed ||
		auth.ConsumedJournalSequence != 0 {
		return false
	}
	if authorized.Identity != req.Identity || started.Identity != req.Identity ||
		authorized.RecoveryOwner != req.Owner || started.RecoveryOwner != req.Owner ||
		authorized.RecoveryGeneration != req.RecoveryGeneration || started.RecoveryGeneration != req.RecoveryGeneration ||
		authorized.FencingGeneration != req.FencingGeneration || started.FencingGeneration != req.FencingGeneration {
		return false
	}
	if authorized.ExecutionAuthorizationID != auth.AuthorizationID || started.ExecutionAuthorizationID != auth.AuthorizationID ||
		authorized.RetryAuthorizationID != "" || started.RetryAuthorizationID != "" {
		return false
	}
	if req.ExpectedHeadSequence != 0 && authorized.JournalSequence != req.ExpectedHeadSequence+1 {
		return false
	}
	if req.ExpectedHeadDigest != "" && authorized.PreviousDigest != req.ExpectedHeadDigest {
		return false
	}
	return true
}

func executionAdmissionPayloadMatchesRecord(authorized, started protocol.Record, auth ExecutionAuthorizationRecord, norm normalizedExecutionAdmission) bool {
	if !executionAdmissionMatchesRequest(authorized, started, auth, norm) {
		return false
	}
	return authorized.TransitionType == protocol.TransitionEffectAuthorized &&
		authorized.PriorState == protocol.StateTPMAdvancementConfirmed &&
		authorized.State == protocol.StateEffectAuthorized &&
		authorized.ExecutionAttempt == 1 && authorized.ExecutionCount == 0 &&
		authorized.EvidenceDigest == norm.req.Identity.Digest() &&
		authorized.EvidenceAssurance == protocol.AssuranceModelOnly &&
		started.TransitionType == protocol.TransitionEffectStarted &&
		started.PriorState == protocol.StateEffectAuthorized &&
		started.State == protocol.StateEffectStarted &&
		started.ExecutionAttempt == 1 && started.ExecutionCount == 0 &&
		started.EvidenceDigest == "effect-started:"+norm.req.Identity.ExternalEffectID &&
		started.EvidenceAssurance == protocol.AssuranceModelOnly &&
		started.PreviousDigest == authorized.RecordDigest &&
		started.JournalSequence == authorized.JournalSequence+1
}

type storedExecutionAdmission struct {
	Authorization ExecutionAuthorizationRecord
	Ledger        protocol.EffectLedgerEntry
	Found         bool
}

func readFirstAttemptAdmissionRecords(records []protocol.Record) (protocol.Record, protocol.Record, bool, error) {
	var authorized, started protocol.Record
	var authorizedCount, startedCount int
	for i, record := range records {
		if record.State == protocol.StateEffectAuthorized {
			authorizedCount++
			if i+1 >= len(records) {
				continue
			}
			next := records[i+1]
			if next.State == protocol.StateEffectStarted && next.TransitionType == protocol.TransitionEffectStarted {
				authorized = record
				started = next
			}
		}
		if record.State == protocol.StateEffectStarted {
			startedCount++
		}
	}
	if authorizedCount == 0 && startedCount == 0 {
		return protocol.Record{}, protocol.Record{}, false, nil
	}
	if authorizedCount != 1 || startedCount != 1 || authorized.RecordDigest == "" || started.RecordDigest == "" {
		return protocol.Record{}, protocol.Record{}, false, corruptf("operation history has partial or duplicate first-attempt execution admission")
	}
	if authorized.JournalSequence == math.MaxUint64 || started.JournalSequence != authorized.JournalSequence+1 {
		return protocol.Record{}, protocol.Record{}, false, corruptf("execution admission records are not consecutive")
	}
	return authorized, started, true, nil
}

func loadFirstAttemptExecutionSideRows(ctx context.Context, q queryRower, operationID string) (storedExecutionAdmission, bool, error) {
	rows, err := q.QueryContext(ctx, `
SELECT authorization_id, attempt_id, protocol_epoch::text, operation_id,
       external_effect_id, effect_fingerprint, execution_attempt::text,
       recovery_owner, recovery_generation::text, fencing_generation::text,
       retry_authorization_id, effect_authorized_sequence::text,
       effect_authorized_digest, effect_started_sequence::text,
       effect_started_digest, consumed, consumed_journal_sequence::text
FROM apex_execution_authorizations
WHERE operation_id = $1
ORDER BY execution_attempt`, operationID)
	if err != nil {
		return storedExecutionAdmission{}, false, err
	}
	var authRows []ExecutionAuthorizationRecord
	for rows.Next() {
		var (
			authID, attemptID, epochText, opID, effectID, fingerprint string
			executionAttemptText, owner, recoveryText, fencingText    string
			retryID                                                   sql.NullString
			authorizedSequenceText, authorizedDigest                  string
			startedSequenceText, startedDigest, consumedSequenceText  string
			consumed                                                  bool
		)
		if err := rows.Scan(&authID, &attemptID, &epochText, &opID, &effectID, &fingerprint,
			&executionAttemptText, &owner, &recoveryText, &fencingText, &retryID,
			&authorizedSequenceText, &authorizedDigest, &startedSequenceText, &startedDigest,
			&consumed, &consumedSequenceText); err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		epoch, err := parseUintField("execution authorization protocol_epoch", epochText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		executionAttempt, err := parseUintField("execution authorization execution_attempt", executionAttemptText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		recovery, err := parseUintField("execution authorization recovery_generation", recoveryText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		fencing, err := parseUintField("execution authorization fencing_generation", fencingText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		authorizedSequence, err := parseUintField("execution authorization authorized_sequence", authorizedSequenceText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		startedSequence, err := parseUintField("execution authorization started_sequence", startedSequenceText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		consumedSequence, err := parseUintField("execution authorization consumed_sequence", consumedSequenceText)
		if err != nil {
			rows.Close()
			return storedExecutionAdmission{}, false, err
		}
		if authID == "" || attemptID == "" || opID != operationID || effectID == "" || fingerprint == "" || owner == "" ||
			!isLowerHexDigest(authorizedDigest) || !isLowerHexDigest(startedDigest) ||
			(retryID.Valid && retryID.String == "") {
			rows.Close()
			return storedExecutionAdmission{}, false, corruptf("execution authorization row for %s is malformed", operationID)
		}
		retryAuthorizationID := ""
		if retryID.Valid {
			retryAuthorizationID = retryID.String
		}
		authRows = append(authRows, ExecutionAuthorizationRecord{
			AuthorizationID: authID,
			Identity: protocol.OperationIdentity{
				AttemptID: attemptID, OperationID: opID, ExternalEffectID: effectID,
				EffectFingerprint: fingerprint, ProtocolEpoch: protocol.ProtocolEpoch(epoch),
				FencingGeneration: fencing,
			},
			ExecutionAttempt: executionAttempt, Owner: owner,
			RecoveryGeneration: recovery, FencingGeneration: fencing,
			RetryAuthorizationID:     retryAuthorizationID,
			EffectAuthorizedSequence: authorizedSequence, EffectAuthorizedDigest: authorizedDigest,
			EffectStartedSequence: startedSequence, EffectStartedDigest: startedDigest,
			Consumed: consumed, ConsumedJournalSequence: consumedSequence,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return storedExecutionAdmission{}, false, err
	}
	if err := rows.Close(); err != nil {
		return storedExecutionAdmission{}, false, err
	}
	if len(authRows) > 1 {
		return storedExecutionAdmission{}, false, corruptf("operation %s has multiple execution authorizations in first-attempt-only store", operationID)
	}

	ledgerRows, err := q.QueryContext(ctx, `
SELECT external_effect_id, attempt_id, protocol_epoch::text, effect_fingerprint,
       fencing_generation::text, authorized_attempt::text, actual_attempt::text,
       execution_count::text, status, authorization_record, authorization_id,
       invocation_started, effect_observed, committed, evidence_id,
       evidence_digest, evidence_assurance, observation_type
FROM apex_effect_ledger
WHERE operation_id = $1
ORDER BY authorized_attempt`, operationID)
	if err != nil {
		return storedExecutionAdmission{}, false, err
	}
	var ledgerEntries []protocol.EffectLedgerEntry
	for ledgerRows.Next() {
		var (
			effectID, attemptID, epochText, fingerprint, fencingText       string
			authorizedAttemptText, actualAttemptText, executionCountText   string
			status, authorizationRecord, authorizationID                   string
			invocationStarted, effectObserved, committed                   bool
			evidenceID, evidenceDigest, evidenceAssurance, observationType sql.NullString
		)
		if err := ledgerRows.Scan(&effectID, &attemptID, &epochText, &fingerprint, &fencingText,
			&authorizedAttemptText, &actualAttemptText, &executionCountText, &status,
			&authorizationRecord, &authorizationID, &invocationStarted, &effectObserved,
			&committed, &evidenceID, &evidenceDigest, &evidenceAssurance, &observationType); err != nil {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, err
		}
		epoch, err := parseUintField("effect ledger protocol_epoch", epochText)
		if err != nil {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, err
		}
		fencing, err := parseUintField("effect ledger fencing_generation", fencingText)
		if err != nil {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, err
		}
		authorizedAttempt, err := parseUintField("effect ledger authorized_attempt", authorizedAttemptText)
		if err != nil {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, err
		}
		actualAttempt, err := parseUintField("effect ledger actual_attempt", actualAttemptText)
		if err != nil {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, err
		}
		executionCount, err := parseUintField("effect ledger execution_count", executionCountText)
		if err != nil {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, err
		}
		if effectID == "" || attemptID == "" || fingerprint == "" || status == "" ||
			authorizationID == "" || !isLowerHexDigest(authorizationRecord) {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, corruptf("effect ledger row for %s is malformed", operationID)
		}
		if evidenceID.Valid || evidenceDigest.Valid || evidenceAssurance.Valid || observationType.Valid {
			ledgerRows.Close()
			return storedExecutionAdmission{}, false, corruptf("first-attempt effect ledger for %s contains evidence", operationID)
		}
		ledgerEntries = append(ledgerEntries, protocol.EffectLedgerEntry{
			Identity: protocol.OperationIdentity{
				AttemptID: attemptID, ProtocolEpoch: protocol.ProtocolEpoch(epoch),
				OperationID: operationID, ExternalEffectID: effectID,
				EffectFingerprint: fingerprint, FencingGeneration: fencing,
			},
			AuthorizedAttempt: authorizedAttempt, ActualAttempt: actualAttempt,
			ExecutionCount: executionCount, Status: protocol.EffectStatus(status),
			AuthorizationRecord: authorizationRecord, AuthorizationID: authorizationID,
			InvocationStarted: invocationStarted, EffectObserved: effectObserved, Committed: committed,
		})
	}
	if err := ledgerRows.Err(); err != nil {
		ledgerRows.Close()
		return storedExecutionAdmission{}, false, err
	}
	if err := ledgerRows.Close(); err != nil {
		return storedExecutionAdmission{}, false, err
	}
	if len(ledgerEntries) > 1 {
		return storedExecutionAdmission{}, false, corruptf("operation %s has multiple effect ledger rows in first-attempt-only store", operationID)
	}
	if len(authRows) == 0 && len(ledgerEntries) == 0 {
		return storedExecutionAdmission{}, false, nil
	}
	if len(authRows) != 1 || len(ledgerEntries) != 1 {
		return storedExecutionAdmission{}, false, corruptf("operation %s has partial execution authorization/ledger side records", operationID)
	}
	return storedExecutionAdmission{Authorization: authRows[0], Ledger: ledgerEntries[0], Found: true}, true, nil
}

func verifyFirstAttemptAdmissionBundle(creation OperationCreationRecords, auth operationAuthority, side storedExecutionAdmission, outstandingEffectID string) (protocol.Record, protocol.Record, error) {
	authorized, started, found, err := readFirstAttemptAdmissionRecords(creation.Records)
	if err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}
	if !found || !side.Found {
		return protocol.Record{}, protocol.Record{}, corruptf("operation %s is missing its T3/T4 admission records", creation.OperationID)
	}
	a := side.Authorization
	if authorized.PriorState != protocol.StateTPMAdvancementConfirmed ||
		authorized.TransitionType != protocol.TransitionEffectAuthorized || authorized.State != protocol.StateEffectAuthorized ||
		started.TransitionType != protocol.TransitionEffectStarted || started.State != protocol.StateEffectStarted ||
		authorized.ExecutionAttempt != 1 || started.ExecutionAttempt != 1 ||
		authorized.ExecutionCount != 0 || started.ExecutionCount != 0 ||
		authorized.EvidenceDigest != authorized.Identity.Digest() ||
		started.EvidenceDigest != "effect-started:"+authorized.Identity.ExternalEffectID ||
		authorized.EvidenceAssurance != protocol.AssuranceModelOnly || started.EvidenceAssurance != protocol.AssuranceModelOnly ||
		authorized.ExecutionAuthorizationID == "" || authorized.ExecutionAuthorizationID != started.ExecutionAuthorizationID ||
		authorized.RetryAuthorizationID != "" || started.RetryAuthorizationID != "" ||
		started.PreviousDigest != authorized.RecordDigest {
		return protocol.Record{}, protocol.Record{}, corruptf("operation %s T4 canonical admission records violate first-attempt protocol", creation.OperationID)
	}
	if a.AuthorizationID != authorized.ExecutionAuthorizationID || !executionIdentityBindingMatches(a.Identity, authorized.Identity) ||
		a.ExecutionAttempt != 1 || a.Owner != authorized.RecoveryOwner ||
		a.RecoveryGeneration != authorized.RecoveryGeneration || a.FencingGeneration != authorized.FencingGeneration ||
		a.RetryAuthorizationID != "" || a.EffectAuthorizedSequence != authorized.JournalSequence ||
		a.EffectAuthorizedDigest != authorized.RecordDigest || a.EffectStartedSequence != started.JournalSequence ||
		a.EffectStartedDigest != started.RecordDigest || a.Consumed || a.ConsumedJournalSequence != 0 {
		return protocol.Record{}, protocol.Record{}, corruptf("operation %s execution authorization row disagrees with canonical admission", creation.OperationID)
	}
	ledger := side.Ledger
	if !executionIdentityBindingMatches(ledger.Identity, authorized.Identity) || ledger.AuthorizedAttempt != 1 || ledger.ActualAttempt != 0 ||
		ledger.ExecutionCount != 0 || ledger.Status != protocol.EffectPending ||
		ledger.AuthorizationRecord != started.RecordDigest || ledger.AuthorizationID != a.AuthorizationID ||
		ledger.InvocationStarted || ledger.EffectObserved || ledger.Committed || ledger.Evidence != (protocol.Evidence{}) {
		return protocol.Record{}, protocol.Record{}, corruptf("operation %s T4 effect ledger disagrees with pending first-attempt admission", creation.OperationID)
	}
	if outstandingEffectID != authorized.Identity.ExternalEffectID {
		return protocol.Record{}, protocol.Record{}, corruptf("operation %s outstanding-effect projection disagrees with T4 canonical start", creation.OperationID)
	}
	if auth.Identity != creation.Latest.Identity && auth.Identity != authorized.Identity {
		return protocol.Record{}, protocol.Record{}, corruptf("operation %s authority identity disagrees with T4 admission", creation.OperationID)
	}
	return authorized, started, nil
}

func executionAdmissionMatchesStored(authorized, started protocol.Record, auth ExecutionAuthorizationRecord, ledger protocol.EffectLedgerEntry, norm normalizedExecutionAdmission) bool {
	if !executionAdmissionPayloadMatchesRecord(authorized, started, auth, norm) {
		return false
	}
	return executionIdentityBindingMatches(ledger.Identity, norm.req.Identity) && ledger.AuthorizedAttempt == 1 && ledger.ActualAttempt == 0 &&
		ledger.ExecutionCount == 0 && ledger.Status == protocol.EffectPending &&
		ledger.AuthorizationID == auth.AuthorizationID && ledger.AuthorizationRecord == started.RecordDigest &&
		!ledger.InvocationStarted && !ledger.EffectObserved && !ledger.Committed && ledger.Evidence == (protocol.Evidence{})
}

func buildFirstAttemptAdmissionRecords(req ExecutionAdmissionRequest, latest protocol.Record, authID string, firstSequence uint64) (protocol.Record, protocol.Record, error) {
	if firstSequence == 0 || firstSequence >= math.MaxUint64 || authID == "" {
		return protocol.Record{}, protocol.Record{}, protocol.ErrSequenceExhausted
	}
	base := protocol.Record{
		Identity:                 req.Identity.Copy(),
		ExecutionAttempt:         1,
		ExecutionCount:           latest.ExecutionCount,
		RecoveryOwner:            req.Owner,
		RecoveryGeneration:       req.RecoveryGeneration,
		FencingGeneration:        req.FencingGeneration,
		CounterGeneration:        latest.CounterGeneration,
		EvidenceAssurance:        protocol.AssuranceModelOnly,
		ExecutionAuthorizationID: authID,
	}
	authorized := base
	authorized.TransitionType = protocol.TransitionEffectAuthorized
	authorized.PriorState = protocol.StateTPMAdvancementConfirmed
	authorized.State = protocol.StateEffectAuthorized
	authorized.EvidenceDigest = req.Identity.Digest()
	authorized = buildNextCanonicalTransition(authorized, latest, firstSequence)
	if err := protocol.ValidateTransition(latest.State, authorized.State); err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}
	if err := authorized.Validate(); err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}

	started := base
	started.TransitionType = protocol.TransitionEffectStarted
	started.PriorState = protocol.StateEffectAuthorized
	started.State = protocol.StateEffectStarted
	started.EvidenceDigest = "effect-started:" + req.Identity.ExternalEffectID
	started = buildNextCanonicalTransition(started, authorized, firstSequence+1)
	if err := protocol.ValidateTransition(authorized.State, started.State); err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}
	if err := started.Validate(); err != nil {
		return protocol.Record{}, protocol.Record{}, err
	}
	return authorized, started, nil
}

func insertFirstAttemptExecutionAuthorization(ctx context.Context, tx *sql.Tx, auth ExecutionAuthorizationRecord) error {
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_execution_authorizations (
    authorization_id, operation_id, attempt_id, protocol_epoch,
    external_effect_id, effect_fingerprint, execution_attempt,
    recovery_owner, recovery_generation, fencing_generation, retry_authorization_id,
    effect_authorized_sequence, effect_authorized_digest,
    effect_started_sequence, effect_started_digest, consumed, consumed_journal_sequence
)
VALUES ($1, $2, $3, $4::numeric, $5, $6, $7::numeric, $8, $9::numeric, $10::numeric,
        NULL, $11::numeric, $12, $13::numeric, $14, FALSE, 0)`,
		auth.AuthorizationID, auth.Identity.OperationID, auth.Identity.AttemptID,
		strconv.FormatUint(uint64(auth.Identity.ProtocolEpoch), 10), auth.Identity.ExternalEffectID,
		auth.Identity.EffectFingerprint, strconv.FormatUint(auth.ExecutionAttempt, 10),
		auth.Owner, strconv.FormatUint(auth.RecoveryGeneration, 10), strconv.FormatUint(auth.FencingGeneration, 10),
		strconv.FormatUint(auth.EffectAuthorizedSequence, 10), auth.EffectAuthorizedDigest,
		strconv.FormatUint(auth.EffectStartedSequence, 10), auth.EffectStartedDigest)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("execution authorization insert affected %d rows", rows)
	}
	return nil
}

func insertFirstAttemptEffectLedger(ctx context.Context, tx *sql.Tx, identity protocol.OperationIdentity, authID string, started protocol.Record, priorCount uint64) error {
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_effect_ledger (
    operation_id, external_effect_id, attempt_id, protocol_epoch,
    effect_fingerprint, fencing_generation, authorized_attempt, actual_attempt,
    execution_count, status, authorization_record, authorization_id,
    invocation_started, effect_observed, committed
)
VALUES ($1, $2, $3, $4::numeric, $5, $6::numeric, 1, 0, $7::numeric,
        'pending', $8, $9, FALSE, FALSE, FALSE)`,
		identity.OperationID, identity.ExternalEffectID, identity.AttemptID,
		strconv.FormatUint(uint64(identity.ProtocolEpoch), 10), identity.EffectFingerprint,
		strconv.FormatUint(identity.FencingGeneration, 10), strconv.FormatUint(priorCount, 10),
		started.RecordDigest, authID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("effect ledger insert affected %d rows", rows)
	}
	return nil
}

func updateFirstAttemptAdmissionProjection(ctx context.Context, tx *sql.Tx, previous operationAuthority, started protocol.Record) error {
	result, err := tx.ExecContext(ctx, `
UPDATE apex_operations
SET latest_sequence = $4::numeric,
    latest_digest = $5,
    latest_state = $6,
    terminal = FALSE,
    outstanding_effect_id = $7,
    projection_version = $8,
    updated_at = clock_timestamp()
WHERE operation_id = $1
  AND latest_sequence = $2::numeric
  AND latest_digest = $3
  AND latest_state = $9
  AND projection_version = $10
  AND projection_current = TRUE`,
		previous.Identity.OperationID,
		strconv.FormatUint(previous.LatestSequence, 10), previous.LatestDigest,
		strconv.FormatUint(started.JournalSequence, 10), started.RecordDigest,
		string(started.State), started.Identity.ExternalEffectID,
		previous.ProjectionVersion+1, protocol.StateTPMAdvancementConfirmed, previous.ProjectionVersion)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("T4 operation projection update affected %d rows", rows)
	}
	return nil
}

func insertExecutionAdmissionIdempotency(ctx context.Context, tx *sql.Tx, norm normalizedExecutionAdmission, started protocol.Record) error {
	result, err := tx.ExecContext(ctx, `
INSERT INTO apex_idempotency_outcomes (
    command_scope, command_key, transaction_id, payload_digest, outcome,
    operation_id, journal_sequence, record_digest
)
VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8)`,
		t4CommandScope, norm.commandKey, norm.transactionID, norm.payloadDigest,
		string(Committed), started.Identity.OperationID,
		strconv.FormatUint(started.JournalSequence, 10), started.RecordDigest)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return corruptf("T4 idempotency insert affected %d rows", rows)
	}
	return nil
}

type executionAdmissionExecutor struct {
	commit       func(*sql.Tx) error
	beforeCommit func(*sql.Tx) error
}

var defaultExecutionAdmissionExecutor = executionAdmissionExecutor{
	commit: func(tx *sql.Tx) error { return tx.Commit() },
}

func AdmitExecution(ctx context.Context, db *sql.DB, req ExecutionAdmissionRequest) (ExecutionAdmissionResult, error) {
	norm, err := normalizeExecutionAdmissionRequest(req)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: NotCommitted}, err
	}
	return admitExecutionWithExecutor(ctx, db, norm, defaultExecutionAdmissionExecutor)
}

func admitExecutionWithExecutor(ctx context.Context, db *sql.DB, norm normalizedExecutionAdmission, exec executionAdmissionExecutor) (ExecutionAdmissionResult, error) {
	if exec.commit == nil {
		exec.commit = defaultExecutionAdmissionExecutor.commit
	}
	var lastErr error
	for attempt := 0; attempt < t1MaxSerializationAttempts; attempt++ {
		result, outcome, err, retry := admitExecutionOnce(ctx, db, norm, exec)
		result.Outcome = outcome
		if retry {
			lastErr = err
			continue
		}
		if outcome == NotCommitted && sqlStateOf(err) == "23505" {
			resolved, resolveErr := ResolveExecutionAdmission(ctx, db, norm.req)
			if resolved.Outcome == Committed || resolved.Outcome == Unknown || resolved.Outcome == CorruptInconsistent {
				if resolveErr != nil {
					return resolved, resolveErr
				}
				return resolved, err
			}
			if resolveErr != nil {
				return resolved, resolveErr
			}
			return ExecutionAdmissionResult{Outcome: NotCommitted}, err
		}
		return result, err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("postgres: T4 serialization attempts exhausted")
	}
	return ExecutionAdmissionResult{Outcome: NotCommitted}, fmt.Errorf("postgres: T4 serialization retries exhausted: %w", lastErr)
}

func admitExecutionOnce(ctx context.Context, db *sql.DB, norm normalizedExecutionAdmission, exec executionAdmissionExecutor) (ExecutionAdmissionResult, CommitOutcome, error, bool) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: false})
	if err != nil {
		return ExecutionAdmissionResult{}, Unknown, fmt.Errorf("postgres: begin T4 transaction: %w", err), false
	}
	finished := false
	defer func() {
		if !finished {
			_ = tx.Rollback()
		}
	}()
	abort := func(cause error, outcome CommitOutcome) (ExecutionAdmissionResult, CommitOutcome, error, bool) {
		rbErr := tx.Rollback()
		finished = true
		if rbErr != nil {
			return ExecutionAdmissionResult{}, Unknown, fmt.Errorf("postgres: T4 rollback indeterminate: cause=%v rollback=%v", cause, rbErr), false
		}
		if outcome == NotCommitted {
			state := sqlStateOf(cause)
			return ExecutionAdmissionResult{}, outcome, cause, state == "40001" || state == "40P01"
		}
		return ExecutionAdmissionResult{}, outcome, cause, false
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

	opID := norm.req.Identity.OperationID
	auth, authFound, err := loadOperationAuthority(ctx, tx, opID)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	creation, creationFound, err := readCreationSet(ctx, tx, opID)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if authFound != creationFound {
		return abort(corruptf("operation authority and creation-set presence disagree for %s", opID), CorruptInconsistent)
	}
	if !creationFound {
		return abort(fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, opID), NotCommitted)
	}
	if err := verifyLoadedTransitionOperation(auth, creation); err != nil {
		return abort(err, CorruptInconsistent)
	}

	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t4CommandScope, norm.commandKey)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	side, sideFound, err := loadFirstAttemptExecutionSideRows(ctx, tx, opID)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	authorized, started, canonicalAdmission, err := locateFirstAttemptAdmission(creation.Records)
	if err != nil {
		return abort(err, CorruptInconsistent)
	}
	if canonicalAdmission != sideFound {
		return abort(corruptf("operation %s canonical admission and T4 side-row presence disagree", opID), CorruptInconsistent)
	}
	if sideFound {
		verifiedAuthorized, verifiedStarted, err := verifyFirstAttemptAdmissionBundle(creation, auth, side, auth.OutstandingEffectID)
		if err != nil {
			return abort(err, CorruptInconsistent)
		}
		authorized, started = verifiedAuthorized, verifiedStarted
	}

	if idemFound {
		if idem.OperationID.Valid && idem.OperationID.String != opID {
			return abort(fmt.Errorf("%w: command key is already bound to another operation", ErrExecutionAdmissionConflict), NotCommitted)
		}
		if !sideFound {
			if idem.Outcome == string(Unknown) {
				return abort(fmt.Errorf("%w: unresolved T4 idempotency row has no write set", ErrUnknownOutcome), Unknown)
			}
			return abort(corruptf("T4 idempotency outcome exists without admission set for %s", opID), CorruptInconsistent)
		}
		if idem.Outcome != string(Committed) && idem.Outcome != string(Unknown) {
			return abort(corruptf("invalid persisted T4 idempotency outcome %q for %s", idem.Outcome, opID), CorruptInconsistent)
		}
		if !transitionIdempotencyMatchesRecord(idem, opID, started) {
			return abort(corruptf("T4 idempotency outcome does not reference EFFECT_STARTED for %s", opID), CorruptInconsistent)
		}
		if idem.PayloadDigest != norm.payloadDigest {
			if executionAdmissionMatchesStored(authorized, started, side.Authorization, side.Ledger, norm) {
				return abort(corruptf("T4 idempotency payload disagrees with matching canonical admission for %s", opID), CorruptInconsistent)
			}
			return abort(fmt.Errorf("%w: command key reused with different T4 payload", ErrExecutionAdmissionConflict), NotCommitted)
		}
		if !executionAdmissionMatchesStored(authorized, started, side.Authorization, side.Ledger, norm) {
			return abort(corruptf("T4 idempotency payload matches but admission set differs for %s", opID), CorruptInconsistent)
		}
		_ = tx.Rollback()
		finished = true
		return ExecutionAdmissionResult{Outcome: Committed, Authorization: side.Authorization, Authorized: authorized, Started: started, Ledger: side.Ledger, Replayed: true}, Committed, nil, false
	}

	if sideFound {
		if executionAdmissionMatchesStored(authorized, started, side.Authorization, side.Ledger, norm) {
			_ = tx.Rollback()
			finished = true
			return ExecutionAdmissionResult{Outcome: Committed, Authorization: side.Authorization, Authorized: authorized, Started: started, Ledger: side.Ledger, Replayed: true}, Committed, nil, false
		}
		return abort(fmt.Errorf("%w: operation already has a different first-attempt admission", ErrExecutionAdmissionConflict), NotCommitted)
	}
	if canonicalAdmission {
		return abort(corruptf("operation %s has canonical admission without side rows", opID), CorruptInconsistent)
	}
	if auth.OutstandingEffectID != "" {
		return abort(corruptf("operation %s has outstanding-effect projection without canonical admission", opID), CorruptInconsistent)
	}
	if auth.Terminal || protocol.IsTerminal(protocol.State(auth.LatestState)) {
		return abort(fmt.Errorf("%w: operation is terminal", protocol.ErrInvalidTransition), NotCommitted)
	}
	if protocol.State(auth.LatestState) == protocol.StateAbsenceProven {
		return abort(fmt.Errorf("%w: retry/T7b admission is excluded", ErrUnsupportedLifecycleOperation), NotCommitted)
	}
	if protocol.State(auth.LatestState) != protocol.StateTPMAdvancementConfirmed {
		return abort(fmt.Errorf("%w: first-attempt admission requires TPM_ADVANCEMENT_CONFIRMED", protocol.ErrInvalidTransition), NotCommitted)
	}
	if auth.CounterGeneration == 0 {
		return abort(protocol.ErrCounterMismatch, NotCommitted)
	}
	if creation.Latest.ExecutionAttempt != 1 || creation.Latest.ExecutionCount != 0 {
		return abort(fmt.Errorf("%w: first-attempt admission requires attempt 1 and prior count 0", protocol.ErrInvalidTransition), NotCommitted)
	}
	if auth.Identity != norm.req.Identity {
		return abort(protocol.ErrIdentityConflict, NotCommitted)
	}
	if auth.Lease.RecoveryOwner != norm.req.Owner || auth.Lease.RecoveryGeneration != norm.req.RecoveryGeneration {
		return abort(protocol.ErrStaleOwner, NotCommitted)
	}
	if auth.FencingGeneration != norm.req.FencingGeneration {
		return abort(protocol.ErrStaleFencing, NotCommitted)
	}
	if err := checkExpectedExecutionHead(norm.req, auth); err != nil {
		return abort(err, NotCommitted)
	}
	if err := ensureTransactionIDUnused(ctx, tx, norm.transactionID); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, NotCommitted)
	}
	if store.highestSequence > math.MaxUint64-2 || allocator.maximum < store.highestSequence+2 {
		return abort(protocol.ErrSequenceExhausted, NotCommitted)
	}

	authNumber, err := AllocateExecutionAuthorizationID(ctx, tx)
	if err != nil {
		if err == sql.ErrNoRows {
			return abort(corruptf("execution authorization allocator row is missing"), CorruptInconsistent)
		}
		if errors.Is(err, protocol.ErrSequenceExhausted) {
			return abort(err, NotCommitted)
		}
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	sequenceAuthorized, err := AllocateCanonicalSequence(ctx, tx)
	if err != nil {
		if err == sql.ErrNoRows {
			return abort(corruptf("canonical sequence allocator row is missing"), CorruptInconsistent)
		}
		if errors.Is(err, protocol.ErrSequenceExhausted) {
			return abort(err, NotCommitted)
		}
		return abort(err, ClassifyCommitError(err))
	}
	sequenceStarted, err := AllocateCanonicalSequence(ctx, tx)
	if err != nil {
		if errors.Is(err, protocol.ErrSequenceExhausted) {
			return abort(err, NotCommitted)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if sequenceAuthorized != store.highestSequence+1 || sequenceStarted != sequenceAuthorized+1 {
		return abort(corruptf("T4 allocators returned non-consecutive canonical sequence numbers"), CorruptInconsistent)
	}
	authID := fmt.Sprintf("exec-auth-%s-%d", opID, authNumber)
	authorizedRecord, startedRecord, err := buildFirstAttemptAdmissionRecords(norm.req, creation.Latest, authID, sequenceAuthorized)
	if err != nil {
		if errors.Is(err, protocol.ErrSequenceExhausted) {
			return abort(err, NotCommitted)
		}
		return abort(err, NotCommitted)
	}
	if startedRecord.JournalSequence != sequenceStarted {
		return abort(corruptf("T4 canonical sequence allocation mismatch"), CorruptInconsistent)
	}

	authRow := ExecutionAuthorizationRecord{
		AuthorizationID: authID, Identity: norm.req.Identity, ExecutionAttempt: 1,
		Owner: norm.req.Owner, RecoveryGeneration: norm.req.RecoveryGeneration,
		FencingGeneration:        norm.req.FencingGeneration,
		EffectAuthorizedSequence: authorizedRecord.JournalSequence,
		EffectAuthorizedDigest:   authorizedRecord.RecordDigest,
		EffectStartedSequence:    startedRecord.JournalSequence,
		EffectStartedDigest:      startedRecord.RecordDigest,
		Consumed:                 false, ConsumedJournalSequence: 0,
	}
	ledger := protocol.EffectLedgerEntry{
		Identity: norm.req.Identity.Copy(), AuthorizedAttempt: 1,
		ExecutionCount: creation.Latest.ExecutionCount, Status: protocol.EffectPending,
		AuthorizationRecord: startedRecord.RecordDigest, AuthorizationID: authID,
	}
	if err := authorizedRecord.Validate(); err != nil {
		return abort(err, NotCommitted)
	}
	if err := startedRecord.Validate(); err != nil {
		return abort(err, NotCommitted)
	}
	if err := insertStoredCanonicalRecord(ctx, tx, authorizedRecord); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertStoredCanonicalRecord(ctx, tx, startedRecord); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertFirstAttemptExecutionAuthorization(ctx, tx, authRow); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertFirstAttemptEffectLedger(ctx, tx, norm.req.Identity, authID, startedRecord, creation.Latest.ExecutionCount); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateFirstAttemptAdmissionProjection(ctx, tx, auth, startedRecord); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := updateStoreTip(ctx, tx, store.highestSequence, startedRecord); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if err := insertExecutionAdmissionIdempotency(ctx, tx, norm, startedRecord); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return abort(err, CorruptInconsistent)
		}
		return abort(err, ClassifyCommitError(err))
	}
	if exec.beforeCommit != nil {
		if err := exec.beforeCommit(tx); err != nil {
			return abort(fmt.Errorf("postgres: T4 pre-commit failure: %w", err), NotCommitted)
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
		return ExecutionAdmissionResult{}, classified, fmt.Errorf("postgres: T4 commit outcome: %w", err),
			classified == NotCommitted && (state == "40001" || state == "40P01")
	}
	finished = true
	return ExecutionAdmissionResult{
		Outcome: Committed, Authorization: authRow, Authorized: authorizedRecord,
		Started: startedRecord, Ledger: ledger,
	}, Committed, nil, false
}

func checkExpectedExecutionHead(req ExecutionAdmissionRequest, auth operationAuthority) error {
	if req.ExpectedHeadSequence != 0 && req.ExpectedHeadSequence != auth.LatestSequence {
		return fmt.Errorf("%w: sequence %d, authoritative head %d", ErrStaleHead, req.ExpectedHeadSequence, auth.LatestSequence)
	}
	if req.ExpectedHeadDigest != "" && req.ExpectedHeadDigest != auth.LatestDigest {
		return fmt.Errorf("%w: digest does not match authoritative operation head", ErrStaleHead)
	}
	return nil
}

func locateFirstAttemptAdmission(records []protocol.Record) (protocol.Record, protocol.Record, bool, error) {
	var authorized, started protocol.Record
	var authCount, startCount int
	for i, record := range records {
		if record.State == protocol.StateEffectAuthorized {
			authCount++
			if i+1 < len(records) && records[i+1].State == protocol.StateEffectStarted {
				authorized, started = record, records[i+1]
			}
		}
		if record.State == protocol.StateEffectStarted {
			startCount++
		}
	}
	if authCount == 0 && startCount == 0 {
		return protocol.Record{}, protocol.Record{}, false, nil
	}
	if authCount != 1 || startCount != 1 || authorized.RecordDigest == "" || started.RecordDigest == "" {
		return protocol.Record{}, protocol.Record{}, false, corruptf("operation history has partial/duplicate T4 first-attempt records")
	}
	if authorized.JournalSequence == math.MaxUint64 || started.JournalSequence != authorized.JournalSequence+1 {
		return protocol.Record{}, protocol.Record{}, false, corruptf("T4 authorization/start sequence pair is not consecutive")
	}
	return authorized, started, true, nil
}

func executionAdmissionResultFromSet(creation OperationCreationRecords, auth operationAuthority, side storedExecutionAdmission, norm normalizedExecutionAdmission, replayed bool) (ExecutionAdmissionResult, error) {
	authorized, started, found, err := locateFirstAttemptAdmission(creation.Records)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, err
	}
	if !found || !side.Found {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 admission is missing canonical or side records")
	}
	if !executionAdmissionPayloadMatchesRecord(authorized, started, side.Authorization, norm) ||
		!executionAdmissionMatchesStored(authorized, started, side.Authorization, side.Ledger, norm) {
		return ExecutionAdmissionResult{Outcome: NotCommitted}, fmt.Errorf("%w: stored T4 admission does not match request", ErrExecutionAdmissionConflict)
	}
	if _, _, err := verifyFirstAttemptAdmissionBundle(creation, auth, side, auth.OutstandingEffectID); err != nil {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, err
	}
	side.Authorization.Identity = authorized.Identity
	side.Ledger.Identity = started.Identity
	return ExecutionAdmissionResult{
		Outcome: Committed, Authorization: side.Authorization, Authorized: authorized,
		Started: started, Ledger: side.Ledger, Replayed: replayed,
	}, nil
}

// ResolveExecutionAdmission reads one serializable snapshot and classifies the
// complete T4 write set. It never mutates state or invokes an executor.
func ResolveExecutionAdmission(ctx context.Context, db *sql.DB, req ExecutionAdmissionRequest) (ExecutionAdmissionResult, error) {
	norm, err := normalizeExecutionAdmissionRequest(req)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: NotCommitted}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return ExecutionAdmissionResult{Outcome: Unknown}, fmt.Errorf("postgres: begin T4 resolution read: %w", err)
	}
	defer tx.Rollback()
	store, err := loadStoreState(ctx, tx, false)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if store.schemaVersion != supportedStoreSchemaVersion {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, fmt.Errorf("%w: %d", ErrUnsupportedSchema, store.schemaVersion)
	}
	allocator, err := loadAllocatorState(ctx, tx, false)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	idem, idemFound, err := loadIdempotencyOutcome(ctx, tx, t4CommandScope, norm.commandKey)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	auth, authFound, err := loadOperationAuthority(ctx, tx, norm.req.Identity.OperationID)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	creation, creationFound, err := readCreationSet(ctx, tx, norm.req.Identity.OperationID)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	if authFound != creationFound {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("operation authority and canonical history presence disagree for %s", norm.req.Identity.OperationID)
	}
	if !creationFound {
		if idemFound {
			if idem.Outcome == string(Unknown) && idem.PayloadDigest == norm.payloadDigest {
				return ExecutionAdmissionResult{Outcome: Unknown}, ErrUnknownOutcome
			}
			return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 idempotency outcome exists without operation %s", norm.req.Identity.OperationID)
		}
		if store.halted {
			return ExecutionAdmissionResult{Outcome: NotCommitted}, ErrStoreHalted
		}
		return ExecutionAdmissionResult{Outcome: NotCommitted}, fmt.Errorf("%w: %s", protocol.ErrOperationNotFound, norm.req.Identity.OperationID)
	}
	if err := verifyLoadedTransitionOperation(auth, creation); err != nil {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, err
	}
	side, sideFound, err := loadFirstAttemptExecutionSideRows(ctx, tx, norm.req.Identity.OperationID)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: classifyResolutionReadError(err)}, err
	}
	authorized, started, canonicalFound, err := locateFirstAttemptAdmission(creation.Records)
	if err != nil {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, err
	}
	if canonicalFound != sideFound {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 canonical admission and side rows are partial for %s", norm.req.Identity.OperationID)
	}
	if idemFound {
		if idem.OperationID.Valid && idem.OperationID.String != norm.req.Identity.OperationID {
			return ExecutionAdmissionResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key belongs to another operation", ErrExecutionAdmissionConflict)
		}
		if !sideFound {
			if idem.Outcome == string(Unknown) && idem.PayloadDigest == norm.payloadDigest {
				return ExecutionAdmissionResult{Outcome: Unknown}, ErrUnknownOutcome
			}
			return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 idempotency outcome has no admission side rows")
		}
		if idem.Outcome != string(Committed) && idem.Outcome != string(Unknown) {
			return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("invalid T4 idempotency outcome %q", idem.Outcome)
		}
		if !transitionIdempotencyMatchesRecord(idem, norm.req.Identity.OperationID, started) {
			return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 idempotency row does not reference EFFECT_STARTED")
		}
		if idem.PayloadDigest != norm.payloadDigest {
			if executionAdmissionMatchesStored(authorized, started, side.Authorization, side.Ledger, norm) {
				return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 idempotency payload disagrees with canonical admission")
			}
			return ExecutionAdmissionResult{Outcome: NotCommitted}, fmt.Errorf("%w: command key reused with different payload", ErrExecutionAdmissionConflict)
		}
		return executionAdmissionResultFromSet(creation, auth, side, norm, true)
	}
	if sideFound {
		if executionAdmissionMatchesStored(authorized, started, side.Authorization, side.Ledger, norm) {
			return executionAdmissionResultFromSet(creation, auth, side, norm, true)
		}
		return ExecutionAdmissionResult{Outcome: NotCommitted}, fmt.Errorf("%w: different first-attempt admission already committed", ErrExecutionAdmissionConflict)
	}
	if canonicalFound {
		return ExecutionAdmissionResult{Outcome: CorruptInconsistent}, corruptf("T4 canonical records lack side rows")
	}
	if auth.Terminal || protocol.IsTerminal(protocol.State(auth.LatestState)) || auth.LatestSequence != creation.Latest.JournalSequence {
		return ExecutionAdmissionResult{Outcome: Unknown}, fmt.Errorf("postgres: operation head advanced without matching T4 write set")
	}
	if err := checkExpectedExecutionHead(norm.req, auth); err != nil {
		return ExecutionAdmissionResult{Outcome: Unknown}, err
	}
	if store.halted {
		return ExecutionAdmissionResult{Outcome: NotCommitted}, ErrStoreHalted
	}
	return ExecutionAdmissionResult{Outcome: NotCommitted}, nil
}
