package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

func takeoverRequestFor(req CreateOperationRequest, newOwner, commandKey string) TakeoverRequest {
	return TakeoverRequest{
		OperationID:                req.Identity.OperationID,
		PreviousOwner:              req.Lease.RecoveryOwner,
		PreviousRecoveryGeneration: req.Lease.RecoveryGeneration,
		PreviousFencingGeneration:  req.Identity.FencingGeneration,
		NewOwner:                   newOwner,
		CommandKey:                 commandKey,
	}
}

func mustNormalizeTakeover(t *testing.T, req TakeoverRequest) normalizedTakeoverRequest {
	t.Helper()
	norm, err := normalizeTakeoverRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	return norm
}

func readTakeoverCounts(t *testing.T, ctx context.Context, db *sql.DB, operationID string) (canonical int, takeovers int) {
	t.Helper()
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id = $1`, operationID).Scan(&canonical); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_lease_takeovers WHERE operation_id = $1`, operationID).Scan(&takeovers); err != nil {
		t.Fatal(err)
	}
	return canonical, takeovers
}

func TestPostgreSQLIntegrationT9TakeoverCommitProjectionEventAndAuthority(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	createReq, created := createForTransition(t, ctx, db, "t9commit")
	opID := createReq.Identity.OperationID
	beforeHigh, _, _ := readGlobalState(t, db)
	newOwner := "owner2-" + opID
	request := takeoverRequestFor(createReq, newOwner, "t9-key-"+opID)

	result, err := Takeover(ctx, db, request)
	if err != nil {
		t.Fatalf("Takeover: %v (outcome=%s)", err, result.Outcome)
	}
	if result.Outcome != Committed || result.Replayed {
		t.Fatalf("unexpected result: outcome=%s replayed=%v", result.Outcome, result.Replayed)
	}
	record := result.Record
	wantIdentity := createReq.Identity.Copy()
	wantIdentity.FencingGeneration = createReq.Identity.FencingGeneration + 1
	if record.Identity != wantIdentity ||
		record.TransitionType != protocol.TransitionLeaseTakeover ||
		record.PriorState != protocol.StateIntentDurable ||
		record.State != protocol.StateIntentDurable ||
		record.ExecutionAttempt != created.Record.ExecutionAttempt ||
		record.ExecutionCount != created.Record.ExecutionCount ||
		record.RecoveryOwner != newOwner ||
		record.RecoveryGeneration != createReq.Lease.RecoveryGeneration+1 ||
		record.FencingGeneration != createReq.Identity.FencingGeneration+1 ||
		record.CounterGeneration != created.Record.CounterGeneration ||
		record.CounterRequestID != created.Record.CounterRequestID ||
		record.EvidenceID != created.Record.EvidenceID ||
		record.EvidenceDigest != created.Record.EvidenceDigest ||
		record.EvidenceAssurance != created.Record.EvidenceAssurance ||
		record.ObservationType != created.Record.ObservationType ||
		record.Evidence != created.Record.Evidence ||
		record.ExecutionAuthorizationID != created.Record.ExecutionAuthorizationID ||
		record.RetryAuthorizationID != created.Record.RetryAuthorizationID ||
		record.TakeoverID != fmt.Sprintf("takeover-%s-%d", opID, beforeHigh+1) ||
		record.PreviousOwner != createReq.Lease.RecoveryOwner ||
		record.PreviousRecoveryGeneration != createReq.Lease.RecoveryGeneration ||
		record.PreviousFencingGeneration != createReq.Identity.FencingGeneration ||
		record.JournalSequence != beforeHigh+1 ||
		record.PreviousDigest != created.Record.RecordDigest ||
		record.RecordDigest != record.Digest() {
		t.Fatalf("committed takeover record mismatch: %+v", record)
	}
	wantLease := protocol.Lease{RecoveryOwner: newOwner, RecoveryGeneration: createReq.Lease.RecoveryGeneration + 1}
	if result.Lease != wantLease {
		t.Fatalf("takeover lease = %+v, want %+v", result.Lease, wantLease)
	}
	wantEvent := protocol.LeaseTakeoverEvent{
		TakeoverID:                 record.TakeoverID,
		AttemptID:                  createReq.Identity.AttemptID,
		ProtocolEpochText:          fmt.Sprint(uint64(createReq.Identity.ProtocolEpoch)),
		OperationID:                opID,
		PreviousOwner:              createReq.Lease.RecoveryOwner,
		NewOwner:                   newOwner,
		TakeoverReason:             "coordinator-takeover",
		PreviousRecoveryGeneration: createReq.Lease.RecoveryGeneration,
		NewRecoveryGeneration:      record.RecoveryGeneration,
		PreviousFencingGeneration:  createReq.Identity.FencingGeneration,
		NewFencingGeneration:       record.FencingGeneration,
		JournalSequence:            record.JournalSequence,
		PreviousDigest:             record.PreviousDigest,
		EventDigest:                record.RecordDigest,
	}
	if result.Event != wantEvent || result.Event != leaseTakeoverEventForRecord(record) {
		t.Fatalf("takeover event mismatch: got=%+v want=%+v", result.Event, wantEvent)
	}

	afterHigh, afterTip, afterAlloc := readGlobalState(t, db)
	if afterHigh != beforeHigh+1 || afterAlloc != afterHigh || afterTip != record.RecordDigest {
		t.Fatalf("global state mismatch: high=%d alloc=%d tip=%q", afterHigh, afterAlloc, afterTip)
	}

	var (
		latestState, latestDigest, latestSeq string
		owner, recoveryGenText, fencingText  string
		terminal, projectionCurrent          bool
		projectionVersion                    int64
	)
	if err := db.QueryRowContext(ctx, `
SELECT latest_state, latest_digest, latest_sequence::text,
       recovery_owner, recovery_generation::text, fencing_generation::text,
       terminal, projection_version, projection_current
FROM apex_operations WHERE operation_id = $1`, opID).Scan(
		&latestState, &latestDigest, &latestSeq,
		&owner, &recoveryGenText, &fencingText,
		&terminal, &projectionVersion, &projectionCurrent,
	); err != nil {
		t.Fatal(err)
	}
	if latestState != string(protocol.StateIntentDurable) ||
		latestDigest != record.RecordDigest ||
		latestSeq != fmt.Sprint(record.JournalSequence) ||
		owner != newOwner ||
		recoveryGenText != fmt.Sprint(record.RecoveryGeneration) ||
		fencingText != fmt.Sprint(record.FencingGeneration) ||
		terminal || !projectionCurrent || projectionVersion != 2 {
		t.Fatalf("operation authority mismatch: state=%s digest=%s seq=%s owner=%s recovery=%s fencing=%s terminal=%v projection=%d/%v",
			latestState, latestDigest, latestSeq, owner, recoveryGenText, fencingText, terminal, projectionVersion, projectionCurrent)
	}

	var (
		stored                                 protocol.LeaseTakeoverEvent
		prevRecText, newRecText, prevFenceText string
		newFenceText, seqText                  string
	)
	if err := db.QueryRowContext(ctx, `
SELECT takeover_id, attempt_id, protocol_epoch::text, operation_id,
       previous_owner, new_owner, takeover_reason,
       previous_recovery_generation::text, new_recovery_generation::text,
       previous_fencing_generation::text, new_fencing_generation::text,
       journal_sequence::text, previous_digest, event_digest
FROM apex_lease_takeovers
WHERE operation_id = $1`, opID).Scan(
		&stored.TakeoverID,
		&stored.AttemptID,
		&stored.ProtocolEpochText,
		&stored.OperationID,
		&stored.PreviousOwner,
		&stored.NewOwner,
		&stored.TakeoverReason,
		&prevRecText,
		&newRecText,
		&prevFenceText,
		&newFenceText,
		&seqText,
		&stored.PreviousDigest,
		&stored.EventDigest,
	); err != nil {
		t.Fatal(err)
	}
	var parseErr error
	if stored.PreviousRecoveryGeneration, parseErr = parseUintField("prev recovery", prevRecText); parseErr != nil {
		t.Fatal(parseErr)
	}
	if stored.NewRecoveryGeneration, parseErr = parseUintField("new recovery", newRecText); parseErr != nil {
		t.Fatal(parseErr)
	}
	if stored.PreviousFencingGeneration, parseErr = parseUintField("prev fencing", prevFenceText); parseErr != nil {
		t.Fatal(parseErr)
	}
	if stored.NewFencingGeneration, parseErr = parseUintField("new fencing", newFenceText); parseErr != nil {
		t.Fatal(parseErr)
	}
	if stored.JournalSequence, parseErr = parseUintField("takeover sequence", seqText); parseErr != nil {
		t.Fatal(parseErr)
	}
	if stored != wantEvent {
		t.Fatalf("stored takeover event mismatch: got=%+v want=%+v", stored, wantEvent)
	}

	var idemOutcome, idemOperation, idemSeq, idemDigest string
	if err := db.QueryRowContext(ctx, `
SELECT outcome, operation_id, journal_sequence::text, record_digest
FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2 AND transaction_id = $3`,
		t9CommandScope, request.CommandKey, t9CommandScope+":"+request.CommandKey).Scan(
		&idemOutcome, &idemOperation, &idemSeq, &idemDigest,
	); err != nil {
		t.Fatal(err)
	}
	if idemOutcome != string(Committed) || idemOperation != opID ||
		idemSeq != fmt.Sprint(record.JournalSequence) || idemDigest != record.RecordDigest {
		t.Fatalf("idempotency mismatch: %s %s %s %s", idemOutcome, idemOperation, idemSeq, idemDigest)
	}

	history, err := VerifyOperationCreation(ctx, db, opID)
	if err != nil {
		t.Fatalf("verify operation history: %v", err)
	}
	if len(history.Records) != 3 || history.Latest != record || history.Records[2] != record {
		t.Fatalf("history length=%d latest=%+v", len(history.Records), history.Latest)
	}

	resolved, err := ResolveTakeover(ctx, db, request)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed ||
		resolved.Record != record || resolved.Event != wantEvent || resolved.Lease != wantLease {
		t.Fatalf("resolve committed: outcome=%s replayed=%v err=%v record=%+v", resolved.Outcome, resolved.Replayed, err, resolved.Record)
	}
	replay, err := Takeover(ctx, db, request)
	if err != nil || replay.Outcome != Committed || !replay.Replayed ||
		replay.Record != record || replay.Event != wantEvent || replay.Lease != wantLease {
		t.Fatalf("idempotent replay: outcome=%s replayed=%v err=%v", replay.Outcome, replay.Replayed, err)
	}
	stillHigh, stillTip, _ := readGlobalState(t, db)
	if stillHigh != afterHigh || stillTip != afterTip {
		t.Fatal("idempotent replay advanced global state")
	}

	// Same command key with a different payload is a conflict without mutation.
	conflictingKey := request
	conflictingKey.NewOwner = "owner3-" + opID
	if res, err := Takeover(ctx, db, conflictingKey); res.Outcome != NotCommitted || !errors.Is(err, ErrTakeoverConflict) {
		t.Fatalf("command key conflict: outcome=%s err=%v", res.Outcome, err)
	}
	// Same predecessor under a new command key is stale after the winner.
	staleKey := request
	staleKey.CommandKey = request.CommandKey + "-new"
	if res, err := Takeover(ctx, db, staleKey); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleOwner) {
		t.Fatalf("stale predecessor: outcome=%s err=%v", res.Outcome, err)
	}
	// Current owner with stale fencing and current state with same new owner.
	staleFencing := TakeoverRequest{
		OperationID:                opID,
		PreviousOwner:              newOwner,
		PreviousRecoveryGeneration: record.RecoveryGeneration,
		PreviousFencingGeneration:  createReq.Identity.FencingGeneration,
		NewOwner:                   "owner3-" + opID,
		CommandKey:                 "t9-stale-fencing-" + opID,
	}
	if res, err := Takeover(ctx, db, staleFencing); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleFencing) {
		t.Fatalf("stale fencing: outcome=%s err=%v", res.Outcome, err)
	}
	sameOwner := staleFencing
	sameOwner.PreviousFencingGeneration = record.FencingGeneration
	sameOwner.NewOwner = newOwner
	sameOwner.CommandKey = "t9-same-owner-" + opID
	if res, err := Takeover(ctx, db, sameOwner); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrLeaseConflict) {
		t.Fatalf("same owner: outcome=%s err=%v", res.Outcome, err)
	}
	if canonical, takeovers := readTakeoverCounts(t, ctx, db, opID); canonical != 3 || takeovers != 1 {
		t.Fatalf("rejected takeovers changed row counts: canonical=%d takeovers=%d", canonical, takeovers)
	}

	// Old authority cannot append an ordinary transition after takeover.
	oldTransition := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:stale", "t9-old-transition-"+opID)
	if res, err := AppendTransition(ctx, db, oldTransition); res.Outcome != NotCommitted ||
		(!errors.Is(err, protocol.ErrStaleFencing) && !errors.Is(err, protocol.ErrStaleOwner)) {
		t.Fatalf("old authority transition: outcome=%s err=%v", res.Outcome, err)
	}
	// New authority can continue the operation.
	newIdentity := createReq.Identity.Copy()
	newIdentity.FencingGeneration = record.FencingGeneration
	newTransition := AppendTransitionRequest{
		Record: sampleTransitionRecord(
			newIdentity,
			record.RecoveryOwner,
			record.RecoveryGeneration,
			protocol.StateReconciliationRequired,
			"reconciliation:new-owner",
		),
		CommandKey: "t9-new-transition-" + opID,
	}
	transitionResult, err := AppendTransition(ctx, db, newTransition)
	if err != nil || transitionResult.Outcome != Committed || transitionResult.Replayed {
		t.Fatalf("new authority transition: outcome=%s replayed=%v err=%v", transitionResult.Outcome, transitionResult.Replayed, err)
	}
	if transitionResult.Record.PriorState != protocol.StateIntentDurable ||
		transitionResult.Record.RecoveryOwner != newOwner ||
		transitionResult.Record.RecoveryGeneration != record.RecoveryGeneration ||
		transitionResult.Record.FencingGeneration != record.FencingGeneration ||
		transitionResult.Record.Identity != newIdentity ||
		transitionResult.Record.PreviousDigest != record.RecordDigest {
		t.Fatalf("new authority transition mismatch: %+v", transitionResult.Record)
	}

	// A second takeover from the new authority appends another event and keeps
	// the current nonterminal state unchanged.
	afterTransitionHigh, _, _ := readGlobalState(t, db)
	secondRequest := TakeoverRequest{
		OperationID:                opID,
		PreviousOwner:              transitionResult.Record.RecoveryOwner,
		PreviousRecoveryGeneration: transitionResult.Record.RecoveryGeneration,
		PreviousFencingGeneration:  transitionResult.Record.FencingGeneration,
		NewOwner:                   "owner3-" + opID,
		CommandKey:                 "t9-second-" + opID,
	}
	second, err := Takeover(ctx, db, secondRequest)
	if err != nil || second.Outcome != Committed || second.Replayed {
		t.Fatalf("second takeover: outcome=%s replayed=%v err=%v", second.Outcome, second.Replayed, err)
	}
	if second.Record.PriorState != protocol.StateReconciliationRequired ||
		second.Record.State != protocol.StateReconciliationRequired ||
		second.Record.JournalSequence != afterTransitionHigh+1 ||
		second.Record.PreviousDigest != transitionResult.Record.RecordDigest ||
		second.Record.PreviousOwner != newOwner ||
		second.Record.RecoveryGeneration != transitionResult.Record.RecoveryGeneration+1 ||
		second.Record.FencingGeneration != transitionResult.Record.FencingGeneration+1 ||
		second.Event.TakeoverReason != takeoverReason {
		t.Fatalf("second takeover mismatch: %+v", second.Record)
	}
	history, err = VerifyOperationCreation(ctx, db, opID)
	if err != nil {
		t.Fatalf("verify history after second takeover: %v", err)
	}
	if len(history.Records) != 5 || history.Latest != second.Record {
		t.Fatalf("history after second takeover length=%d latest=%+v", len(history.Records), history.Latest)
	}
}

func TestPostgreSQLIntegrationT9RejectionsAndTerminalOverflowHaltSchema(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	createReq, created := createForTransition(t, ctx, db, "t9reject")
	opID := createReq.Identity.OperationID
	highBefore, tipBefore, _ := readGlobalState(t, db)

	type headRow struct {
		owner, recovery, fencing, latestSeq, latestDigest, latestState string
		terminal, projectionCurrent                                    bool
		projectionVersion                                              int64
	}
	readHead := func() headRow {
		var row headRow
		if err := db.QueryRowContext(ctx, `
SELECT recovery_owner, recovery_generation::text, fencing_generation::text,
       latest_sequence::text, latest_digest, latest_state,
       terminal, projection_version, projection_current
FROM apex_operations WHERE operation_id = $1`, opID).Scan(
			&row.owner, &row.recovery, &row.fencing,
			&row.latestSeq, &row.latestDigest, &row.latestState,
			&row.terminal, &row.projectionVersion, &row.projectionCurrent,
		); err != nil {
			t.Fatal(err)
		}
		return row
	}
	originalHead := readHead()
	assertNoMutation := func(label string) {
		t.Helper()
		high, tip, _ := readGlobalState(t, db)
		if high != highBefore || tip != tipBefore {
			t.Fatalf("%s mutated global state: high=%d tip=%q", label, high, tip)
		}
		if canonical, takeovers := readTakeoverCounts(t, ctx, db, opID); canonical != 2 || takeovers != 0 {
			t.Fatalf("%s changed row counts: canonical=%d takeovers=%d", label, canonical, takeovers)
		}
		if head := readHead(); head != originalHead {
			t.Fatalf("%s changed operation authority: got=%+v want=%+v", label, head, originalHead)
		}
	}

	base := takeoverRequestFor(createReq, "owner2-"+opID, "")
	cases := []struct {
		name string
		req  TakeoverRequest
		want error
	}{
		{"missing operation", TakeoverRequest{
			OperationID:                "missing-" + opID,
			PreviousOwner:              createReq.Lease.RecoveryOwner,
			PreviousRecoveryGeneration: 1,
			PreviousFencingGeneration:  1,
			NewOwner:                   "owner2-missing",
			CommandKey:                 "t9-missing-" + opID,
		}, protocol.ErrOperationNotFound},
		{"empty previous owner", func() TakeoverRequest {
			req := base
			req.PreviousOwner = ""
			req.CommandKey = "t9-empty-owner-" + opID
			return req
		}(), protocol.ErrStaleOwner},
		{"wrong previous owner", func() TakeoverRequest {
			req := base
			req.PreviousOwner = "other-owner"
			req.CommandKey = "t9-wrong-owner-" + opID
			return req
		}(), protocol.ErrStaleOwner},
		{"zero recovery generation", func() TakeoverRequest {
			req := base
			req.PreviousRecoveryGeneration = 0
			req.CommandKey = "t9-zero-recovery-" + opID
			return req
		}(), protocol.ErrStaleOwner},
		{"wrong recovery generation", func() TakeoverRequest {
			req := base
			req.PreviousRecoveryGeneration = 2
			req.CommandKey = "t9-wrong-recovery-" + opID
			return req
		}(), protocol.ErrStaleOwner},
		{"zero fencing generation", func() TakeoverRequest {
			req := base
			req.PreviousFencingGeneration = 0
			req.CommandKey = "t9-zero-fencing-" + opID
			return req
		}(), protocol.ErrStaleFencing},
		{"wrong fencing generation", func() TakeoverRequest {
			req := base
			req.PreviousFencingGeneration = 2
			req.CommandKey = "t9-wrong-fencing-" + opID
			return req
		}(), protocol.ErrStaleFencing},
		{"empty new owner", func() TakeoverRequest {
			req := base
			req.NewOwner = ""
			req.CommandKey = "t9-empty-new-" + opID
			return req
		}(), protocol.ErrLeaseConflict},
		{"same new owner", func() TakeoverRequest {
			req := base
			req.NewOwner = req.PreviousOwner
			req.CommandKey = "t9-same-new-" + opID
			return req
		}(), protocol.ErrLeaseConflict},
		{"stale expected head sequence", func() TakeoverRequest {
			req := base
			req.ExpectedHeadSequence = highBefore - 1
			req.CommandKey = "t9-stale-seq-" + opID
			return req
		}(), ErrStaleHead},
		{"stale expected head digest", func() TakeoverRequest {
			req := base
			req.ExpectedHeadDigest = strings.Repeat("a", 64)
			req.CommandKey = "t9-stale-digest-" + opID
			return req
		}(), ErrStaleHead},
		{"malformed expected head digest", func() TakeoverRequest {
			req := base
			req.ExpectedHeadDigest = "not-a-digest"
			req.CommandKey = "t9-malformed-digest-" + opID
			return req
		}(), ErrStaleHead},
		{"reused transaction ID", func() TakeoverRequest {
			req := base
			req.CommandKey = "t9-tx-reuse-" + opID
			req.TransactionID = createReq.TransactionID
			return req
		}(), ErrOperationConflict},
	}
	for _, tc := range cases {
		res, err := Takeover(ctx, db, tc.req)
		if res.Outcome != NotCommitted || !errors.Is(err, tc.want) {
			t.Fatalf("%s: outcome=%s lease=%+v err=%v want=%v", tc.name, res.Outcome, res.Lease, err, tc.want)
		}
		assertNoMutation(tc.name)
	}
	for _, req := range []TakeoverRequest{
		{OperationID: opID, PreviousOwner: createReq.Lease.RecoveryOwner, PreviousRecoveryGeneration: 1, PreviousFencingGeneration: 1, NewOwner: "owner2-x", CommandKey: "   "},
		{OperationID: opID, PreviousOwner: createReq.Lease.RecoveryOwner, PreviousRecoveryGeneration: 1, PreviousFencingGeneration: 1, NewOwner: "owner2-x", CommandKey: "t9-bad-tx-" + opID, TransactionID: "\t"},
	} {
		res, err := Takeover(ctx, db, req)
		if res.Outcome != NotCommitted || err == nil {
			t.Fatalf("malformed metadata: outcome=%s err=%v", res.Outcome, err)
		}
		assertNoMutation("malformed metadata")
	}

	// Capacity exhaustion rejects without mutation.
	var originalMaximum string
	if err := db.QueryRowContext(ctx, `
SELECT maximum::text FROM apex_sequence_allocators
WHERE allocator_name = 'canonical_journal_sequence'`).Scan(&originalMaximum); err != nil {
		t.Fatal(err)
	}
	restoreMaximum := func() {
		if _, err := db.ExecContext(context.Background(), `
UPDATE apex_sequence_allocators SET maximum = $1::numeric
WHERE allocator_name = 'canonical_journal_sequence'`, originalMaximum); err != nil {
			t.Errorf("restore allocator maximum: %v", err)
		}
	}
	defer restoreMaximum()
	if _, err := db.ExecContext(ctx, `
UPDATE apex_sequence_allocators SET maximum = $1::numeric
WHERE allocator_name = 'canonical_journal_sequence'`, fmt.Sprint(highBefore)); err != nil {
		t.Fatal(err)
	}
	capacityReq := base
	capacityReq.CommandKey = "t9-capacity-" + opID
	if res, err := Takeover(ctx, db, capacityReq); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("capacity exhaustion: outcome=%s err=%v", res.Outcome, err)
	}
	restoreMaximum()
	assertNoMutation("capacity exhaustion")

	// Unsupported schema and halted store reject both commit and resolution.
	var originalSchema int64
	var originalHaltScope, originalHaltStatus sql.NullString
	if err := db.QueryRowContext(ctx, `
SELECT schema_version, halt_scope, halt_status FROM apex_store_state WHERE singleton = TRUE`).Scan(
		&originalSchema, &originalHaltScope, &originalHaltStatus,
	); err != nil {
		t.Fatal(err)
	}
	restoreStore := func() {
		if _, err := db.ExecContext(context.Background(), `
UPDATE apex_store_state SET schema_version = $1, halt_scope = $2, halt_status = $3
WHERE singleton = TRUE`, originalSchema, originalHaltScope, originalHaltStatus); err != nil {
			t.Errorf("restore store state: %v", err)
		}
	}
	defer restoreStore()
	if _, err := db.ExecContext(ctx, `UPDATE apex_store_state SET schema_version = 999 WHERE singleton = TRUE`); err != nil {
		t.Fatal(err)
	}
	unsupportedReq := base
	unsupportedReq.CommandKey = "t9-schema-" + opID
	if res, err := Takeover(ctx, db, unsupportedReq); res.Outcome != NotCommitted || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema takeover: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveTakeover(ctx, db, unsupportedReq); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema resolve: outcome=%s err=%v", res.Outcome, err)
	}
	restoreStore()
	if _, err := db.ExecContext(ctx, `
UPDATE apex_store_state SET halt_scope = 'store', halt_status = 'HALTED' WHERE singleton = TRUE`); err != nil {
		t.Fatal(err)
	}
	if res, err := Takeover(ctx, db, unsupportedReq); res.Outcome != NotCommitted || !errors.Is(err, ErrStoreHalted) {
		t.Fatalf("halted takeover: outcome=%s err=%v", res.Outcome, err)
	}
	missingReq := base
	missingReq.OperationID = "missing-halted-" + opID
	missingReq.CommandKey = "t9-halted-missing-" + opID
	if res, err := ResolveTakeover(ctx, db, missingReq); res.Outcome != NotCommitted || !errors.Is(err, ErrStoreHalted) {
		t.Fatalf("halted absent resolve: outcome=%s err=%v", res.Outcome, err)
	}
	restoreStore()

	// Terminal operation rejects takeover without changing authority.
	terminalCreate, _ := createForTransition(t, ctx, db, "t9terminal")
	terminalID := terminalCreate.Identity.OperationID
	quarantine := transitionRequestFor(terminalCreate, protocol.StateQuarantined, "quarantine:t9", "t9-quarantine-"+terminalID)
	if res, err := AppendTransition(ctx, db, quarantine); err != nil || res.Outcome != Committed {
		t.Fatalf("quarantine for T9: outcome=%s err=%v", res.Outcome, err)
	}
	terminalHigh, terminalTip, _ := readGlobalState(t, db)
	terminalReq := takeoverRequestFor(terminalCreate, "owner2-"+terminalID, "t9-terminal-"+terminalID)
	if res, err := Takeover(ctx, db, terminalReq); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrQuarantined) {
		t.Fatalf("terminal takeover: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveTakeover(ctx, db, terminalReq); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrQuarantined) {
		t.Fatalf("terminal resolve: outcome=%s err=%v", res.Outcome, err)
	}
	afterTerminalHigh, afterTerminalTip, _ := readGlobalState(t, db)
	if afterTerminalHigh != terminalHigh || afterTerminalTip != terminalTip {
		t.Fatal("terminal takeover rejection mutated global state")
	}
	if canonical, takeovers := readTakeoverCounts(t, ctx, db, terminalID); canonical != 3 || takeovers != 0 {
		t.Fatalf("terminal rejection row counts: canonical=%d takeovers=%d", canonical, takeovers)
	}

	// The original operation remains eligible after all rejection cases.
	success := base
	success.CommandKey = "t9-after-rejects-" + opID
	if res, err := Takeover(ctx, db, success); err != nil || res.Outcome != Committed || res.Replayed {
		t.Fatalf("takeover after rejected attempts: outcome=%s replayed=%v err=%v", res.Outcome, res.Replayed, err)
	}
	_ = created
}

func TestPostgreSQLIntegrationT9ConcurrentTakeovers(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Concurrent identical requests: exactly one commit, all observe the same
	// canonical takeover/event, and only one sequence is allocated.
	createReq, _ := createForTransition(t, ctx, db, "t9concurrent-same")
	opID := createReq.Identity.OperationID
	beforeHigh, _, _ := readGlobalState(t, db)
	base := takeoverRequestFor(createReq, "owner2-"+opID, "t9-concurrent-key-"+opID)
	const workers = 8
	type outcome struct {
		result TakeoverResult
		err    error
	}
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := base
			req.TransactionID = fmt.Sprintf("%s-%d", base.CommandKey, i)
			cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := Takeover(cctx, db, req)
			results <- outcome{result: res, err: err}
		}(i)
	}
	wg.Wait()
	close(results)
	winnerCount := 0
	var committed TakeoverResult
	for out := range results {
		if out.err != nil || out.result.Outcome != Committed {
			t.Fatalf("concurrent same takeover: outcome=%s replayed=%v err=%v", out.result.Outcome, out.result.Replayed, out.err)
		}
		if !out.result.Replayed {
			winnerCount++
		}
		if committed.Record.RecordDigest == "" {
			committed = out.result
		} else if out.result.Record != committed.Record || out.result.Event != committed.Event || out.result.Lease != committed.Lease {
			t.Fatal("concurrent callers observed different takeover results")
		}
	}
	if winnerCount != 1 {
		t.Fatalf("winner count = %d, want 1", winnerCount)
	}
	afterSame, tipAfterSame, _ := readGlobalState(t, db)
	if afterSame != beforeHigh+1 || tipAfterSame != committed.Record.RecordDigest {
		t.Fatalf("concurrent same-request global state mismatch: high=%d tip=%q", afterSame, tipAfterSame)
	}
	if canonical, takeovers := readTakeoverCounts(t, ctx, db, opID); canonical != 3 || takeovers != 1 {
		t.Fatalf("concurrent same-request row counts: canonical=%d takeovers=%d", canonical, takeovers)
	}

	// Concurrent conflicting takeovers from one predecessor: exactly one winner.
	rivalCreate, _ := createForTransition(t, ctx, db, "t9concurrent-rival")
	rivalID := rivalCreate.Identity.OperationID
	rivalHigh, _, _ := readGlobalState(t, db)
	const rivals = 8
	rivalResults := make(chan outcome, rivals)
	for i := 0; i < rivals; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			req := takeoverRequestFor(rivalCreate, fmt.Sprintf("owner-rival-%d-%s", i, rivalID), fmt.Sprintf("t9-rival-%d-%s", i, rivalID))
			res, err := Takeover(cctx, db, req)
			rivalResults <- outcome{result: res, err: err}
		}(i)
	}
	wg.Wait()
	close(rivalResults)
	winners := 0
	losers := 0
	var winner TakeoverResult
	for out := range rivalResults {
		switch {
		case out.err == nil && out.result.Outcome == Committed && !out.result.Replayed:
			winners++
			winner = out.result
		case out.result.Outcome == NotCommitted && (errors.Is(out.err, protocol.ErrStaleOwner) || errors.Is(out.err, protocol.ErrStaleFencing)):
			losers++
			if out.result.Lease != (protocol.Lease{}) {
				t.Fatalf("loser returned lease: %+v", out.result.Lease)
			}
		default:
			t.Fatalf("unexpected rival outcome: outcome=%s replayed=%v lease=%+v err=%v",
				out.result.Outcome, out.result.Replayed, out.result.Lease, out.err)
		}
	}
	if winners != 1 || losers != rivals-1 {
		t.Fatalf("rival winners=%d losers=%d want 1/%d", winners, losers, rivals-1)
	}
	afterRivalHigh, afterRivalTip, _ := readGlobalState(t, db)
	if afterRivalHigh != rivalHigh+1 || afterRivalTip != winner.Record.RecordDigest {
		t.Fatalf("rival global state mismatch: high=%d tip=%q", afterRivalHigh, afterRivalTip)
	}
	if canonical, takeovers := readTakeoverCounts(t, ctx, db, rivalID); canonical != 3 || takeovers != 1 {
		t.Fatalf("rival row counts: canonical=%d takeovers=%d", canonical, takeovers)
	}
	if winner.Event.NewOwner != winner.Record.RecoveryOwner ||
		winner.Lease != (protocol.Lease{RecoveryOwner: winner.Record.RecoveryOwner, RecoveryGeneration: 2}) {
		t.Fatalf("winner binding mismatch: %+v", winner)
	}
	if _, err := VerifyOperationCreation(ctx, db, rivalID); err != nil {
		t.Fatalf("verify rival history: %v", err)
	}

	// Concurrent takeovers for distinct operations allocate contiguous unique
	// global sequences and each writes its own projection/event.
	const distinct = 4
	creates := make([]CreateOperationRequest, distinct)
	for i := range creates {
		creates[i], _ = createForTransition(t, ctx, db, fmt.Sprintf("t9concurrent-diff-%d", i))
	}
	beforeDistinct, _, _ := readGlobalState(t, db)
	seqResults := make(chan struct {
		result TakeoverResult
		err    error
	}, distinct)
	for i := range creates {
		wg.Add(1)
		go func(r CreateOperationRequest, i int) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			req := takeoverRequestFor(r, fmt.Sprintf("owner-diff-%d-%s", i, r.Identity.OperationID), fmt.Sprintf("t9-diff-%d-%s", i, r.Identity.OperationID))
			res, err := Takeover(cctx, db, req)
			seqResults <- struct {
				result TakeoverResult
				err    error
			}{result: res, err: err}
		}(creates[i], i)
	}
	wg.Wait()
	close(seqResults)
	sequences := make([]uint64, 0, distinct)
	for out := range seqResults {
		if out.err != nil || out.result.Outcome != Committed || out.result.Replayed {
			t.Fatalf("distinct takeover: outcome=%s replayed=%v err=%v", out.result.Outcome, out.result.Replayed, out.err)
		}
		sequences = append(sequences, out.result.Record.JournalSequence)
	}
	sort.Slice(sequences, func(i, j int) bool { return sequences[i] < sequences[j] })
	for i, seq := range sequences {
		if want := beforeDistinct + uint64(i+1); seq != want {
			t.Fatalf("sorted takeover sequence[%d] = %d, want %d", i, seq, want)
		}
	}
	afterDistinct, _, afterAlloc := readGlobalState(t, db)
	if afterDistinct != beforeDistinct+distinct || afterAlloc != afterDistinct {
		t.Fatalf("distinct takeover global state: high=%d alloc=%d", afterDistinct, afterAlloc)
	}
	for _, r := range creates {
		if _, err := VerifyOperationCreation(ctx, db, r.Identity.OperationID); err != nil {
			t.Fatalf("verify %s: %v", r.Identity.OperationID, err)
		}
	}
}

func TestPostgreSQLIntegrationT9RollbackAndUnknownResolution(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Pre-commit failure rolls back all T9 rows.
	createBefore, _ := createForTransition(t, ctx, db, "t9rollback")
	opBefore := createBefore.Identity.OperationID
	highBefore, tipBefore, _ := readGlobalState(t, db)
	beforeReq := takeoverRequestFor(createBefore, "owner2-"+opBefore, "t9-before-"+opBefore)
	preCommitExec := takeoverExecutor{
		commit: defaultTakeoverExecutor.commit,
		beforeCommit: func(*sql.Tx) error {
			return errors.New("injected T9 pre-commit failure")
		},
	}
	res, err := takeoverWithExecutor(ctx, db, mustNormalizeTakeover(t, beforeReq), preCommitExec)
	if res.Outcome != NotCommitted || err == nil {
		t.Fatalf("pre-commit failure: outcome=%s err=%v", res.Outcome, err)
	}
	afterRollbackHigh, afterRollbackTip, _ := readGlobalState(t, db)
	if afterRollbackHigh != highBefore || afterRollbackTip != tipBefore {
		t.Fatal("T9 rollback changed global state")
	}
	if canonical, takeovers := readTakeoverCounts(t, ctx, db, opBefore); canonical != 2 || takeovers != 0 {
		t.Fatalf("T9 rollback left rows: canonical=%d takeovers=%d", canonical, takeovers)
	}
	var idemCount int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_scope = $1 AND command_key = $2`,
		t9CommandScope, beforeReq.CommandKey).Scan(&idemCount); err != nil {
		t.Fatal(err)
	}
	if idemCount != 0 {
		t.Fatalf("T9 rollback left %d idempotency rows", idemCount)
	}
	resolved, err := ResolveTakeover(ctx, db, beforeReq)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve rolled back takeover: outcome=%s err=%v", resolved.Outcome, err)
	}
	retry, err := Takeover(ctx, db, beforeReq)
	if err != nil || retry.Outcome != Committed || retry.Replayed {
		t.Fatalf("retry after rollback: outcome=%s replayed=%v err=%v", retry.Outcome, retry.Replayed, err)
	}
	if retry.Record.PreviousOwner != createBefore.Lease.RecoveryOwner ||
		retry.Record.PreviousRecoveryGeneration != createBefore.Lease.RecoveryGeneration ||
		retry.Record.PreviousFencingGeneration != createBefore.Identity.FencingGeneration ||
		retry.Record.PreviousDigest == "" {
		t.Fatalf("retry predecessor binding mismatch: %+v", retry.Record)
	}

	// Lost acknowledgement after durable commit: UNKNOWN then resolves COMMITTED.
	createAfter, _ := createForTransition(t, ctx, db, "t9unknown-after")
	opAfter := createAfter.Identity.OperationID
	afterReq := takeoverRequestFor(createAfter, "owner2-"+opAfter, "t9-after-"+opAfter)
	commitCalls := 0
	afterCommitExec := takeoverExecutor{
		commit: func(tx *sql.Tx) error {
			commitCalls++
			if err := tx.Commit(); err != nil {
				return err
			}
			return errors.New("simulated lost T9 commit acknowledgement")
		},
	}
	unknownResult, err := takeoverWithExecutor(ctx, db, mustNormalizeTakeover(t, afterReq), afterCommitExec)
	if unknownResult.Outcome != Unknown || err == nil {
		t.Fatalf("lost-ack after commit: outcome=%s err=%v", unknownResult.Outcome, err)
	}
	if commitCalls != 1 {
		t.Fatalf("commit calls = %d, want 1", commitCalls)
	}
	resolved, err = ResolveTakeover(ctx, db, afterReq)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed {
		t.Fatalf("resolve after lost ack: outcome=%s replayed=%v err=%v", resolved.Outcome, resolved.Replayed, err)
	}
	highAfterUnknown, tipAfterUnknown, _ := readGlobalState(t, db)
	if _, err := VerifyOperationCreation(ctx, db, opAfter); err != nil {
		t.Fatalf("verify after lost-ack commit: %v", err)
	}
	duplicate, err := Takeover(ctx, db, afterReq)
	if err != nil || duplicate.Outcome != Committed || !duplicate.Replayed ||
		duplicate.Record != resolved.Record || duplicate.Event != resolved.Event {
		t.Fatalf("duplicate after resolved commit: outcome=%s replayed=%v err=%v", duplicate.Outcome, duplicate.Replayed, err)
	}
	stillHigh, stillTip, _ := readGlobalState(t, db)
	if stillHigh != highAfterUnknown || stillTip != tipAfterUnknown {
		t.Fatal("duplicate after UNKNOWN advanced global state")
	}

	// Lost acknowledgement before commit: UNKNOWN then resolves NOT_COMMITTED.
	createLostBefore, _ := createForTransition(t, ctx, db, "t9unknown-before")
	opLostBefore := createLostBefore.Identity.OperationID
	lostBeforeReq := takeoverRequestFor(createLostBefore, "owner2-"+opLostBefore, "t9-lost-before-"+opLostBefore)
	beforeCalls := 0
	beforeLostExec := takeoverExecutor{
		commit: func(*sql.Tx) error {
			beforeCalls++
			return errors.New("simulated lost T9 acknowledgement before commit")
		},
	}
	unknownResult, err = takeoverWithExecutor(ctx, db, mustNormalizeTakeover(t, lostBeforeReq), beforeLostExec)
	if unknownResult.Outcome != Unknown || err == nil {
		t.Fatalf("lost-ack before commit: outcome=%s err=%v", unknownResult.Outcome, err)
	}
	if beforeCalls != 1 {
		t.Fatalf("before-commit calls = %d, want 1", beforeCalls)
	}
	resolved, err = ResolveTakeover(ctx, db, lostBeforeReq)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve absent takeover: outcome=%s err=%v", resolved.Outcome, err)
	}
	committed, err := Takeover(ctx, db, lostBeforeReq)
	if err != nil || committed.Outcome != Committed || committed.Replayed {
		t.Fatalf("retry after resolved NOT_COMMITTED: outcome=%s replayed=%v err=%v", committed.Outcome, committed.Replayed, err)
	}

	// A request that lost its predecessor before committing resolves
	// NOT_COMMITTED stale, never a blind retry/unknown commit.
	createLoser, _ := createForTransition(t, ctx, db, "t9resolve-loser")
	opLoser := createLoser.Identity.OperationID
	loserRequest := takeoverRequestFor(createLoser, "owner-loser-"+opLoser, "t9-loser-"+opLoser)
	rivalRequest := takeoverRequestFor(createLoser, "owner-winner-"+opLoser, "t9-winner-"+opLoser)
	if res, err := Takeover(ctx, db, rivalRequest); err != nil || res.Outcome != Committed {
		t.Fatalf("rival takeover: outcome=%s err=%v", res.Outcome, err)
	}
	resolved, err = ResolveTakeover(ctx, db, loserRequest)
	if resolved.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleOwner) {
		t.Fatalf("resolve stale loser: outcome=%s err=%v", resolved.Outcome, err)
	}

	// A request pinned to an older head resolves UNKNOWN when an ordinary
	// transition advanced the head without satisfying its takeover.
	createHead, createdHead := createForTransition(t, ctx, db, "t9resolve-head")
	opHead := createHead.Identity.OperationID
	headRequest := takeoverRequestFor(createHead, "owner-head-"+opHead, "t9-head-"+opHead)
	headRequest.ExpectedHeadSequence = createdHead.Record.JournalSequence
	headRequest.ExpectedHeadDigest = createdHead.Record.RecordDigest
	headResult, err := ResolveTakeover(ctx, db, headRequest)
	if err != nil || headResult.Outcome != NotCommitted {
		t.Fatalf("resolve fresh operation: outcome=%s err=%v", headResult.Outcome, err)
	}
	advance := transitionRequestFor(createHead, protocol.StateReconciliationRequired, "reconciliation:head", "t9-head-advance-"+opHead)
	if res, err := AppendTransition(ctx, db, advance); err != nil || res.Outcome != Committed {
		t.Fatalf("advance head for T9 resolve: outcome=%s err=%v", res.Outcome, err)
	}
	headResult, err = ResolveTakeover(ctx, db, headRequest)
	if headResult.Outcome != Unknown || !errors.Is(err, ErrStaleHead) {
		t.Fatalf("resolve stale head: outcome=%s err=%v", headResult.Outcome, err)
	}
	if res, err := Takeover(ctx, db, headRequest); res.Outcome != NotCommitted || !errors.Is(err, ErrStaleHead) {
		t.Fatalf("takeover stale head: outcome=%s err=%v", res.Outcome, err)
	}
}

func TestPostgreSQLIntegrationT9FailClosedInconsistentState(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	commitTakeover := func(prefix string) (CreateOperationRequest, TakeoverRequest, TakeoverResult) {
		t.Helper()
		createReq, _ := createForTransition(t, ctx, db, prefix)
		opID := createReq.Identity.OperationID
		req := takeoverRequestFor(createReq, "owner2-"+opID, "t9-corrupt-"+opID)
		res, err := Takeover(ctx, db, req)
		if err != nil || res.Outcome != Committed || res.Replayed {
			t.Fatalf("%s setup takeover: outcome=%s replayed=%v err=%v", prefix, res.Outcome, res.Replayed, err)
		}
		return createReq, req, res
	}
	currentTakeoverRequest := func(createReq CreateOperationRequest, res TakeoverResult, key string) TakeoverRequest {
		return TakeoverRequest{
			OperationID:                createReq.Identity.OperationID,
			PreviousOwner:              res.Record.RecoveryOwner,
			PreviousRecoveryGeneration: res.Record.RecoveryGeneration,
			PreviousFencingGeneration:  res.Record.FencingGeneration,
			NewOwner:                   "owner-next-" + createReq.Identity.OperationID,
			CommandKey:                 key,
		}
	}
	assertCorrupt := func(label, opID string, req TakeoverRequest, createReq CreateOperationRequest, res TakeoverResult) {
		t.Helper()
		if _, err := VerifyOperationCreation(ctx, db, opID); !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("%s verify: err=%v, want ErrCorruptStore", label, err)
		}
		next := currentTakeoverRequest(createReq, res, "t9-next-"+label+"-"+opID)
		if out, err := Takeover(ctx, db, next); out.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("%s takeover: outcome=%s err=%v", label, out.Outcome, err)
		}
		if out, err := ResolveTakeover(ctx, db, req); out.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("%s resolve: outcome=%s err=%v", label, out.Outcome, err)
		}
	}

	// Missing takeover event mirror.
	createA, reqA, resA := commitTakeover("t9missing-event")
	if _, err := db.ExecContext(ctx, `DELETE FROM apex_lease_takeovers WHERE operation_id = $1`, createA.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	assertCorrupt("missing-event", createA.Identity.OperationID, reqA, createA, resA)

	// Tampered takeover event mirror.
	createB, reqB, resB := commitTakeover("t9tamper-event")
	if _, err := db.ExecContext(ctx, `
UPDATE apex_lease_takeovers SET new_owner = 'forged-owner' WHERE operation_id = $1`, createB.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	assertCorrupt("tampered-event", createB.Identity.OperationID, reqB, createB, resB)

	// Tampered event digest.
	createC, reqC, resC := commitTakeover("t9tamper-event-digest")
	if _, err := db.ExecContext(ctx, `
UPDATE apex_lease_takeovers SET event_digest = $2 WHERE operation_id = $1`,
		createC.Identity.OperationID, strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	assertCorrupt("tampered-event-digest", createC.Identity.OperationID, reqC, createC, resC)

	// Tampered operation authority projection.
	createD, reqD, resD := commitTakeover("t9tamper-authority")
	if _, err := db.ExecContext(ctx, `
UPDATE apex_operations SET recovery_owner = 'forged-owner' WHERE operation_id = $1`, createD.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	assertCorrupt("tampered-authority", createD.Identity.OperationID, reqD, createD, resD)

	// Tampered canonical takeover payload fails decode/digest validation.
	createE, reqE, resE := commitTakeover("t9tamper-payload")
	if _, err := db.ExecContext(ctx, `
UPDATE apex_canonical_records SET payload_canonical_hex = '00'
WHERE operation_id = $1 AND journal_sequence = $2::numeric`,
		createE.Identity.OperationID, fmt.Sprint(resE.Record.JournalSequence)); err != nil {
		t.Fatal(err)
	}
	assertCorrupt("tampered-payload", createE.Identity.OperationID, reqE, createE, resE)
}
