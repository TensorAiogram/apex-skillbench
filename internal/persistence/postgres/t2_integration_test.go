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

func transitionRequestFor(req CreateOperationRequest, state protocol.State, evidenceDigest, commandKey string) AppendTransitionRequest {
	return AppendTransitionRequest{
		Record: sampleTransitionRecord(
			req.Identity,
			req.Lease.RecoveryOwner,
			req.Lease.RecoveryGeneration,
			state,
			evidenceDigest,
		),
		CommandKey: commandKey,
	}
}

func createForTransition(t *testing.T, ctx context.Context, db *sql.DB, prefix string) (CreateOperationRequest, CreateOperationResult) {
	t.Helper()
	req := sampleCreation(t, uniqueIntegrationID(prefix))
	res, err := CreateOperation(ctx, db, req)
	if err != nil || res.Outcome != Committed || res.Replayed {
		t.Fatalf("create operation: outcome=%s replayed=%v err=%v", res.Outcome, res.Replayed, err)
	}
	return req, res
}

func TestPostgreSQLIntegrationT2CommitProjectionDuplicateAndTerminal(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	createReq, created := createForTransition(t, ctx, db, "t2commit")
	opID := createReq.Identity.OperationID
	beforeHigh, beforeTip, _ := readGlobalState(t, db)
	reconcile := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-key-"+opID)

	result, err := AppendTransition(ctx, db, reconcile)
	if err != nil {
		t.Fatalf("AppendTransition reconciliation: %v (outcome=%s)", err, result.Outcome)
	}
	if result.Outcome != Committed || result.Replayed {
		t.Fatalf("unexpected result: outcome=%s replayed=%v", result.Outcome, result.Replayed)
	}
	record := result.Record
	if record.State != protocol.StateReconciliationRequired ||
		record.TransitionType != protocol.TransitionReconciliationRequired ||
		record.PriorState != protocol.StateIntentDurable ||
		record.JournalSequence != beforeHigh+1 ||
		record.PreviousDigest != created.Record.RecordDigest ||
		record.RecordDigest != record.Digest() ||
		record.ExecutionAttempt != 1 || record.ExecutionCount != 0 {
		t.Fatalf("committed transition mismatch: %+v", record)
	}
	afterHigh, afterTip, afterAlloc := readGlobalState(t, db)
	if afterHigh != beforeHigh+1 || afterAlloc != afterHigh || afterTip != record.RecordDigest {
		t.Fatalf("global state mismatch: high=%d alloc=%d tip=%q", afterHigh, afterAlloc, afterTip)
	}
	var (
		latestState, latestDigest, latestSeq, terminalFlag string
		projectionVersion                                  int64
		projectionCurrent                                  bool
	)
	if err := db.QueryRowContext(ctx, `
SELECT latest_state, latest_digest, latest_sequence::text, terminal::text, projection_version, projection_current
FROM apex_operations WHERE operation_id = $1`, opID).Scan(
		&latestState, &latestDigest, &latestSeq, &terminalFlag, &projectionVersion, &projectionCurrent,
	); err != nil {
		t.Fatal(err)
	}
	if latestState != string(protocol.StateReconciliationRequired) ||
		latestDigest != record.RecordDigest ||
		latestSeq != fmt.Sprint(record.JournalSequence) ||
		terminalFlag != "false" || projectionVersion != 2 || !projectionCurrent {
		t.Fatalf("operation head mismatch: state=%s digest=%s seq=%s terminal=%s version=%d current=%v",
			latestState, latestDigest, latestSeq, terminalFlag, projectionVersion, projectionCurrent)
	}
	var idemOutcome, idemOperation, idemSeq, idemDigest string
	if err := db.QueryRowContext(ctx, `
SELECT outcome, operation_id, journal_sequence::text, record_digest
FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2 AND transaction_id = $3`,
		t2CommandScope, reconcile.CommandKey, t2CommandScope+":"+reconcile.CommandKey).Scan(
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
	if len(history.Records) != 3 || history.Latest != record {
		t.Fatalf("history length=%d latest=%+v", len(history.Records), history.Latest)
	}

	resolved, err := ResolveTransition(ctx, db, reconcile)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed || resolved.Record != record {
		t.Fatalf("resolve committed: outcome=%s replayed=%v err=%v record=%+v", resolved.Outcome, resolved.Replayed, err, resolved.Record)
	}
	replay, err := AppendTransition(ctx, db, reconcile)
	if err != nil || replay.Outcome != Committed || !replay.Replayed || replay.Record != record {
		t.Fatalf("idempotent replay: outcome=%s replayed=%v err=%v", replay.Outcome, replay.Replayed, err)
	}

	// Exact signed duplicate with a different command key returns the existing
	// record without allocating a sequence or new idempotency row.
	signedDuplicate := reconcile
	signedDuplicate.CommandKey = reconcile.CommandKey + "-signed"
	signedDuplicate.TransactionID = signedDuplicate.CommandKey
	signedDuplicate.Record = record
	signedReplay, err := AppendTransition(ctx, db, signedDuplicate)
	if err != nil || signedReplay.Outcome != Committed || !signedReplay.Replayed || signedReplay.Record != record {
		t.Fatalf("signed duplicate: outcome=%s replayed=%v err=%v", signedReplay.Outcome, signedReplay.Replayed, err)
	}
	highAfterReplay, tipAfterReplay, _ := readGlobalState(t, db)
	if highAfterReplay != afterHigh || tipAfterReplay != afterTip {
		t.Fatal("duplicate transitions advanced global state")
	}

	// Reusing a command key with a different payload is a conflict.
	conflictingKey := reconcile
	conflictingKey.Record.EvidenceDigest = "reconciliation:other"
	conflictResult, err := AppendTransition(ctx, db, conflictingKey)
	if conflictResult.Outcome != NotCommitted || !errors.Is(err, ErrTransitionConflict) {
		t.Fatalf("command key conflict: outcome=%s err=%v", conflictResult.Outcome, err)
	}
	// Same transition/prior with different fields is rejected without
	// mutating the head.
	conflictingPayload := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:other", "t2-conflict-"+opID)
	conflictingPayload.Record.PriorState = protocol.StateIntentDurable
	conflictResult, err = AppendTransition(ctx, db, conflictingPayload)
	if conflictResult.Outcome != NotCommitted || err == nil {
		t.Fatalf("conflicting payload: outcome=%s err=%v", conflictResult.Outcome, err)
	}

	// A transition to the same state again is illegal from the new head.
	invalidRepeat := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:repeat", "t2-repeat-"+opID)
	invalidRepeatResult, err := AppendTransition(ctx, db, invalidRepeat)
	if invalidRepeatResult.Outcome != NotCommitted || !errors.Is(err, protocol.ErrInvalidTransition) {
		t.Fatalf("repeated reconciliation: outcome=%s err=%v", invalidRepeatResult.Outcome, err)
	}

	quarantine := transitionRequestFor(createReq, protocol.StateQuarantined, "quarantine:test", "t2-quarantine-"+opID)
	final, err := AppendTransition(ctx, db, quarantine)
	if err != nil || final.Outcome != Committed || final.Replayed {
		t.Fatalf("quarantine transition: outcome=%s replayed=%v err=%v", final.Outcome, final.Replayed, err)
	}
	if final.Record.State != protocol.StateQuarantined ||
		final.Record.TransitionType != protocol.TransitionQuarantined ||
		final.Record.PriorState != protocol.StateReconciliationRequired ||
		final.Record.JournalSequence != afterHigh+1 ||
		final.Record.PreviousDigest != record.RecordDigest {
		t.Fatalf("quarantine record mismatch: %+v", final.Record)
	}
	var terminal bool
	if err := db.QueryRowContext(ctx, `
SELECT terminal FROM apex_operations WHERE operation_id = $1`, opID).Scan(&terminal); err != nil {
		t.Fatal(err)
	}
	if !terminal {
		t.Fatal("quarantined operation is not marked terminal")
	}
	afterFinalHigh, afterFinalTip, _ := readGlobalState(t, db)
	if afterFinalHigh != afterHigh+1 || afterFinalTip != final.Record.RecordDigest {
		t.Fatalf("final global state mismatch: high=%d tip=%q", afterFinalHigh, afterFinalTip)
	}
	afterTerminal, err := AppendTransition(ctx, db, transitionRequestFor(createReq, protocol.StateQuarantined, "quarantine:again", "t2-terminal-"+opID))
	if afterTerminal.Outcome != NotCommitted || err == nil {
		t.Fatalf("terminal transition accepted: outcome=%s err=%v", afterTerminal.Outcome, err)
	}
	stillHigh, stillTip, _ := readGlobalState(t, db)
	if stillHigh != afterFinalHigh || stillTip != afterFinalTip {
		t.Fatal("terminal rejection mutated global state")
	}
	_ = beforeTip
}

func TestPostgreSQLIntegrationT2RejectionsAndForgery(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	createReq, created := createForTransition(t, ctx, db, "t2reject")
	opID := createReq.Identity.OperationID
	highBefore, tipBefore, _ := readGlobalState(t, db)

	assertNoMutation := func(label string) {
		t.Helper()
		high, tip, _ := readGlobalState(t, db)
		if high != highBefore || tip != tipBefore {
			t.Fatalf("%s mutated global state: high=%d tip=%q", label, high, tip)
		}
		var count int
		if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id = $1`, opID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 2 {
			t.Fatalf("%s left canonical count %d", label, count)
		}
	}

	forgedPrior := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-forged-prior-"+opID)
	forgedPrior.Record.PriorState = protocol.StatePrepared
	if res, err := AppendTransition(ctx, db, forgedPrior); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrPriorStateConflict) {
		t.Fatalf("forged prior: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("forged prior")

	forgedSequence := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-forged-seq-"+opID)
	forgedSequence.Record.JournalSequence = 99
	if res, err := AppendTransition(ctx, db, forgedSequence); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrPreviousDigestMismatch) {
		t.Fatalf("forged sequence: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("forged sequence")

	forgedDigest := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-forged-digest-"+opID)
	forgedDigest.Record.JournalSequence = highBefore + 1
	forgedDigest.Record.PreviousDigest = created.Record.RecordDigest
	forgedDigest.Record.RecordDigest = strings.Repeat("a", 64)
	if res, err := AppendTransition(ctx, db, forgedDigest); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrDigestMismatch) {
		t.Fatalf("forged digest: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("forged digest")

	forgedPrevious := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-forged-prev-"+opID)
	forgedPrevious.Record.JournalSequence = highBefore + 1
	forgedPrevious.Record.PreviousDigest = strings.Repeat("b", 64)
	forgedPrevious.Record.TransitionType = protocol.TransitionReconciliationRequired
	forgedPrevious.Record.RecordDigest = forgedPrevious.Record.Digest()
	if res, err := AppendTransition(ctx, db, forgedPrevious); res.Outcome != NotCommitted ||
		(!errors.Is(err, protocol.ErrPreviousDigestMismatch) && !errors.Is(err, protocol.ErrDigestMismatch)) {
		t.Fatalf("forged previous digest: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("forged previous digest")

	staleOwner := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-stale-owner-"+opID)
	staleOwner.Record.RecoveryOwner = "other-owner"
	if res, err := AppendTransition(ctx, db, staleOwner); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleOwner) {
		t.Fatalf("stale owner: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("stale owner")

	staleFencing := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-stale-fencing-"+opID)
	staleFencing.Record.FencingGeneration = createReq.Identity.FencingGeneration + 1
	staleFencing.Record.Identity.FencingGeneration = staleFencing.Record.FencingGeneration
	if res, err := AppendTransition(ctx, db, staleFencing); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleFencing) {
		t.Fatalf("stale fencing: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("stale fencing")

	sensitive := transitionRequestFor(createReq, protocol.StateEffectAuthorized, "effect:test", "t2-sensitive-"+opID)
	if res, err := AppendTransition(ctx, db, sensitive); res.Outcome != NotCommitted || !errors.Is(err, ErrSensitiveTransition) {
		t.Fatalf("sensitive transition: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("sensitive transition")

	attemptConflict := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-attempt-"+opID)
	attemptConflict.Record.ExecutionAttempt = 2
	if res, err := AppendTransition(ctx, db, attemptConflict); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrInvalidTransition) {
		t.Fatalf("attempt mismatch: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("attempt mismatch")

	counterConflict := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-counter-"+opID)
	counterConflict.Record.CounterGeneration = 1
	if res, err := AppendTransition(ctx, db, counterConflict); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrCounterMismatch) {
		t.Fatalf("counter mismatch: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("counter mismatch")

	longTx := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-tx-reuse-"+opID)
	longTx.TransactionID = createReq.TransactionID
	if res, err := AppendTransition(ctx, db, longTx); res.Outcome != NotCommitted || !errors.Is(err, ErrOperationConflict) {
		t.Fatalf("transaction ID reuse: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("transaction ID reuse")

	missing := sampleCreation(t, uniqueIntegrationID("t2missing"))
	if res, err := AppendTransition(ctx, db, transitionRequestFor(missing, protocol.StateReconciliationRequired, "reconciliation:test", "t2-missing")); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrOperationNotFound) {
		t.Fatalf("missing operation: outcome=%s err=%v", res.Outcome, err)
	}
	assertNoMutation("missing operation")
}

func TestPostgreSQLIntegrationT2ConcurrentTransitions(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Concurrent identical requests for one operation: exactly one commit, all
	// callers observe the same canonical record and no extra sequence.
	createReq, _ := createForTransition(t, ctx, db, "t2concurrent-same")
	beforeHigh, _, _ := readGlobalState(t, db)
	base := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-concurrent-key-"+createReq.Identity.OperationID)
	const workers = 8
	type outcome struct {
		result AppendTransitionResult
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
			res, err := AppendTransition(cctx, db, req)
			results <- outcome{result: res, err: err}
		}(i)
	}
	wg.Wait()
	close(results)
	winnerCount := 0
	var committed protocol.Record
	for out := range results {
		if out.err != nil || out.result.Outcome != Committed {
			t.Fatalf("concurrent same request: outcome=%s replayed=%v err=%v", out.result.Outcome, out.result.Replayed, out.err)
		}
		if !out.result.Replayed {
			winnerCount++
		}
		if committed.RecordDigest == "" {
			committed = out.result.Record
		} else if out.result.Record != committed {
			t.Fatal("concurrent callers observed different canonical records")
		}
	}
	if winnerCount != 1 {
		t.Fatalf("winner count = %d, want 1", winnerCount)
	}
	afterSame, tipAfterSame, _ := readGlobalState(t, db)
	if afterSame != beforeHigh+1 || tipAfterSame != committed.RecordDigest {
		t.Fatalf("concurrent same-request global state mismatch: high=%d tip=%q", afterSame, tipAfterSame)
	}

	// Concurrent transitions for different operations allocate contiguous
	// unique global sequences.
	const distinct = 8
	creates := make([]CreateOperationRequest, distinct)
	for i := range creates {
		creates[i], _ = createForTransition(t, ctx, db, fmt.Sprintf("t2concurrent-diff-%d", i))
	}
	beforeDistinct, _, _ := readGlobalState(t, db)
	seqResults := make(chan struct {
		record protocol.Record
		err    error
	}, distinct)
	for i := range creates {
		wg.Add(1)
		go func(r CreateOperationRequest, i int) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			req := transitionRequestFor(r, protocol.StateReconciliationRequired, "reconciliation:test", fmt.Sprintf("t2-distinct-%d-%s", i, r.Identity.OperationID))
			res, err := AppendTransition(cctx, db, req)
			if err != nil || res.Outcome != Committed || res.Replayed {
				seqResults <- struct {
					record protocol.Record
					err    error
				}{record: res.Record, err: fmt.Errorf("outcome=%s replayed=%v err=%v", res.Outcome, res.Replayed, err)}
				return
			}
			seqResults <- struct {
				record protocol.Record
				err    error
			}{record: res.Record}
		}(creates[i], i)
	}
	wg.Wait()
	close(seqResults)
	sequences := make([]uint64, 0, distinct)
	for out := range seqResults {
		if out.err != nil {
			t.Fatal(out.err)
		}
		sequences = append(sequences, out.record.JournalSequence)
	}
	sort.Slice(sequences, func(i, j int) bool { return sequences[i] < sequences[j] })
	for i, seq := range sequences {
		if want := beforeDistinct + uint64(i+1); seq != want {
			t.Fatalf("sorted transition sequence[%d] = %d, want %d", i, seq, want)
		}
	}
	afterDistinct, _, afterAlloc := readGlobalState(t, db)
	if afterDistinct != beforeDistinct+distinct || afterAlloc != afterDistinct {
		t.Fatalf("distinct transition global state: high=%d alloc=%d", afterDistinct, afterAlloc)
	}
	for _, r := range creates {
		if _, err := VerifyOperationCreation(ctx, db, r.Identity.OperationID); err != nil {
			t.Fatalf("verify %s: %v", r.Identity.OperationID, err)
		}
	}
}

func TestPostgreSQLIntegrationT2RollbackAndUnknownResolution(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	createReq, created := createForTransition(t, ctx, db, "t2rollback")
	opID := createReq.Identity.OperationID
	beforeHigh, beforeTip, _ := readGlobalState(t, db)
	request := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-rollback-"+opID)

	exec := transitionExecutor{
		commit: defaultTransitionExecutor.commit,
		beforeCommit: func(*sql.Tx) error {
			return errors.New("injected T2 pre-commit failure")
		},
	}
	res, err := appendTransitionWithExecutor(ctx, db, mustNormalizeTransition(t, request), exec)
	if res.Outcome != NotCommitted || err == nil {
		t.Fatalf("pre-commit failure: outcome=%s err=%v", res.Outcome, err)
	}
	afterRollbackHigh, afterRollbackTip, _ := readGlobalState(t, db)
	if afterRollbackHigh != beforeHigh || afterRollbackTip != beforeTip {
		t.Fatal("T2 rollback changed global state")
	}
	var count int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_scope = $1 AND command_key = $2`,
		t2CommandScope, request.CommandKey).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rollback left %d idempotency rows", count)
	}
	resolved, err := ResolveTransition(ctx, db, request)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve rolled back transition: outcome=%s err=%v", resolved.Outcome, err)
	}
	retry, err := AppendTransition(ctx, db, request)
	if err != nil || retry.Outcome != Committed || retry.Replayed {
		t.Fatalf("retry after rollback: outcome=%s replayed=%v err=%v", retry.Outcome, retry.Replayed, err)
	}
	if retry.Record.PriorState != protocol.StateIntentDurable || retry.Record.PreviousDigest != created.Record.RecordDigest {
		t.Fatalf("retry derived link mismatch: %+v", retry.Record)
	}

	// Lost acknowledgement after durable commit: UNKNOWN then resolved COMMITTED.
	createAfter, _ := createForTransition(t, ctx, db, "t2unknown-after")
	afterCommitReq := transitionRequestFor(createAfter, protocol.StateReconciliationRequired, "reconciliation:test", "t2-after-"+createAfter.Identity.OperationID)
	commitCalls := 0
	afterCommitExec := transitionExecutor{
		commit: func(tx *sql.Tx) error {
			commitCalls++
			if err := tx.Commit(); err != nil {
				return err
			}
			return errors.New("simulated lost T2 commit acknowledgement")
		},
	}
	unknownResult, err := appendTransitionWithExecutor(ctx, db, mustNormalizeTransition(t, afterCommitReq), afterCommitExec)
	if unknownResult.Outcome != Unknown || err == nil {
		t.Fatalf("lost-ack after commit: outcome=%s err=%v", unknownResult.Outcome, err)
	}
	if commitCalls != 1 {
		t.Fatalf("commit calls = %d, want 1", commitCalls)
	}
	resolved, err = ResolveTransition(ctx, db, afterCommitReq)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed {
		t.Fatalf("resolve after lost ack: outcome=%s replayed=%v err=%v", resolved.Outcome, resolved.Replayed, err)
	}
	highAfterUnknown, tipAfterUnknown, _ := readGlobalState(t, db)
	duplicate, err := AppendTransition(ctx, db, afterCommitReq)
	if err != nil || duplicate.Outcome != Committed || !duplicate.Replayed || duplicate.Record != resolved.Record {
		t.Fatalf("duplicate after resolved commit: outcome=%s replayed=%v err=%v", duplicate.Outcome, duplicate.Replayed, err)
	}
	stillHigh, stillTip, _ := readGlobalState(t, db)
	if stillHigh != highAfterUnknown || stillTip != tipAfterUnknown {
		t.Fatal("duplicate after UNKNOWN advanced global state")
	}

	// Lost acknowledgement before commit: UNKNOWN then resolved NOT_COMMITTED.
	createBefore, _ := createForTransition(t, ctx, db, "t2unknown-before")
	beforeCommitReq := transitionRequestFor(createBefore, protocol.StateReconciliationRequired, "reconciliation:test", "t2-before-"+createBefore.Identity.OperationID)
	beforeCalls := 0
	beforeExec := transitionExecutor{
		commit: func(*sql.Tx) error {
			beforeCalls++
			return errors.New("simulated lost T2 acknowledgement before commit")
		},
	}
	unknownResult, err = appendTransitionWithExecutor(ctx, db, mustNormalizeTransition(t, beforeCommitReq), beforeExec)
	if unknownResult.Outcome != Unknown || err == nil {
		t.Fatalf("lost-ack before commit: outcome=%s err=%v", unknownResult.Outcome, err)
	}
	if beforeCalls != 1 {
		t.Fatalf("before-commit calls = %d, want 1", beforeCalls)
	}
	resolved, err = ResolveTransition(ctx, db, beforeCommitReq)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve absent transition: outcome=%s err=%v", resolved.Outcome, err)
	}
	committed, err := AppendTransition(ctx, db, beforeCommitReq)
	if err != nil || committed.Outcome != Committed || committed.Replayed {
		t.Fatalf("retry after resolved NOT_COMMITTED: outcome=%s replayed=%v err=%v", committed.Outcome, committed.Replayed, err)
	}

	// Resolving an uncommitted request against an advanced head remains UNKNOWN.
	staleHead := transitionRequestFor(createReq, protocol.StateQuarantined, "quarantine:stale", "t2-stale-head-"+opID)
	staleHead.ExpectedHeadSequence = created.Record.JournalSequence
	staleHead.ExpectedHeadDigest = created.Record.RecordDigest
	resolved, err = ResolveTransition(ctx, db, staleHead)
	if resolved.Outcome != Unknown || err == nil {
		t.Fatalf("stale-head resolution: outcome=%s err=%v", resolved.Outcome, err)
	}
}

func mustNormalizeTransition(t *testing.T, req AppendTransitionRequest) normalizedTransitionRequest {
	t.Helper()
	norm, err := normalizeTransitionRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	return norm
}

func TestPostgreSQLIntegrationT2FailClosedInconsistentState(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	createReq, _ := createForTransition(t, ctx, db, "t2failclosed")
	opID := createReq.Identity.OperationID
	request := transitionRequestFor(createReq, protocol.StateReconciliationRequired, "reconciliation:test", "t2-failclosed-"+opID)
	highBefore, tipBefore, _ := readGlobalState(t, db)

	// Halted store and unsupported schema reject without mutation.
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
	if res, err := AppendTransition(ctx, db, request); res.Outcome != NotCommitted || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema append: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveTransition(ctx, db, request); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema resolve: outcome=%s err=%v", res.Outcome, err)
	}
	restoreStore()
	if _, err := db.ExecContext(ctx, `
UPDATE apex_store_state SET halt_scope = 'store', halt_status = 'HALTED' WHERE singleton = TRUE`); err != nil {
		t.Fatal(err)
	}
	if res, err := AppendTransition(ctx, db, request); res.Outcome != NotCommitted || !errors.Is(err, ErrStoreHalted) {
		t.Fatalf("halted append: outcome=%s err=%v", res.Outcome, err)
	}
	restoreStore()

	// Capacity exhaustion rejects and leaves global state untouched.
	var originalMaximum string
	if err := db.QueryRowContext(ctx, `
SELECT maximum::text FROM apex_sequence_allocators
WHERE allocator_name = 'canonical_journal_sequence'`).Scan(&originalMaximum); err != nil {
		t.Fatal(err)
	}
	restoreMax := func() {
		if _, err := db.ExecContext(context.Background(), `
UPDATE apex_sequence_allocators SET maximum = $1::numeric
WHERE allocator_name = 'canonical_journal_sequence'`, originalMaximum); err != nil {
			t.Errorf("restore allocator maximum: %v", err)
		}
	}
	defer restoreMax()
	if _, err := db.ExecContext(ctx, `
UPDATE apex_sequence_allocators SET maximum = $1::numeric
WHERE allocator_name = 'canonical_journal_sequence'`, fmt.Sprint(highBefore)); err != nil {
		t.Fatal(err)
	}
	if res, err := AppendTransition(ctx, db, request); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("capacity exhaustion: outcome=%s err=%v", res.Outcome, err)
	}
	restoreMax()
	highNow, tipNow, _ := readGlobalState(t, db)
	if highNow != highBefore || tipNow != tipBefore {
		t.Fatal("rejected T2 attempts mutated global state")
	}

	// Corrupted operation head projection fails closed on both append and resolve.
	var originalLatestState, originalLatestDigest, originalLatestSeq string
	var originalTerminal, originalProjectionCurrent bool
	var originalProjectionVersion int64
	if err := db.QueryRowContext(ctx, `
SELECT latest_state, latest_digest, latest_sequence::text, terminal, projection_version, projection_current
FROM apex_operations WHERE operation_id = $1`, opID).Scan(
		&originalLatestState, &originalLatestDigest, &originalLatestSeq,
		&originalTerminal, &originalProjectionVersion, &originalProjectionCurrent,
	); err != nil {
		t.Fatal(err)
	}
	restoreHead := func() {
		if _, err := db.ExecContext(context.Background(), `
UPDATE apex_operations
SET latest_state = $1, latest_digest = $2, latest_sequence = $3::numeric,
    terminal = $4, projection_version = $5, projection_current = $6
WHERE operation_id = $7`,
			originalLatestState, originalLatestDigest, originalLatestSeq,
			originalTerminal, originalProjectionVersion, originalProjectionCurrent, opID); err != nil {
			t.Errorf("restore head: %v", err)
		}
	}
	defer restoreHead()
	if _, err := db.ExecContext(ctx, `
UPDATE apex_operations SET latest_state = 'PREPARED' WHERE operation_id = $1`, opID); err != nil {
		t.Fatal(err)
	}
	if res, err := AppendTransition(ctx, db, request); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt head append: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveTransition(ctx, db, request); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt head resolve: outcome=%s err=%v", res.Outcome, err)
	}
	restoreHead()
	if res, err := AppendTransition(ctx, db, request); err != nil || res.Outcome != Committed || res.Replayed {
		t.Fatalf("append after head restore: outcome=%s replayed=%v err=%v", res.Outcome, res.Replayed, err)
	}

	// Corrupted canonical payload fails closed.
	committed := request
	committedResult, err := ResolveTransition(ctx, db, committed)
	if err != nil || committedResult.Outcome != Committed {
		t.Fatalf("resolve committed before corruption: outcome=%s err=%v", committedResult.Outcome, err)
	}
	var originalHex, originalSHA string
	if err := db.QueryRowContext(ctx, `
SELECT payload_canonical_hex, payload_canonical_sha256
FROM apex_canonical_records
WHERE operation_id = $1 AND journal_sequence = $2::numeric`,
		opID, fmt.Sprint(committedResult.Record.JournalSequence),
	).Scan(&originalHex, &originalSHA); err != nil {
		t.Fatal(err)
	}
	restorePayload := func() {
		if _, err := db.ExecContext(context.Background(), `
UPDATE apex_canonical_records SET payload_canonical_hex = $1, payload_canonical_sha256 = $2
WHERE operation_id = $3 AND journal_sequence = $4::numeric`,
			originalHex, originalSHA, opID, fmt.Sprint(committedResult.Record.JournalSequence)); err != nil {
			t.Errorf("restore payload: %v", err)
		}
	}
	defer restorePayload()
	if _, err := db.ExecContext(ctx, `
UPDATE apex_canonical_records SET payload_canonical_hex = $1
WHERE operation_id = $2 AND journal_sequence = $3::numeric`,
		strings.Repeat("00", 16), opID, fmt.Sprint(committedResult.Record.JournalSequence)); err != nil {
		t.Fatal(err)
	}
	next := transitionRequestFor(createReq, protocol.StateQuarantined, "quarantine:test", "t2-corrupt-"+opID)
	if res, err := AppendTransition(ctx, db, next); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt payload append: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveTransition(ctx, db, committed); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt payload resolve: outcome=%s err=%v", res.Outcome, err)
	}
}
