package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

func seedConfirmedCounterPrestate(t *testing.T, ctx context.Context, db *sql.DB, req CreateOperationRequest) (protocol.Record, protocol.Record) {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	store, err := loadStoreState(ctx, tx, true)
	if err != nil {
		t.Fatal(err)
	}
	allocator, err := loadAllocatorState(ctx, tx, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyGlobalChainState(ctx, tx, store, allocator); err != nil {
		t.Fatal(err)
	}
	auth, found, err := loadOperationAuthority(ctx, tx, req.Identity.OperationID)
	if err != nil || !found {
		t.Fatalf("load operation authority: found=%v err=%v", found, err)
	}
	creation, found, err := readCreationSet(ctx, tx, req.Identity.OperationID)
	if err != nil || !found {
		t.Fatalf("read creation set: found=%v err=%v", found, err)
	}
	if creation.Latest.State != protocol.StateIntentDurable || auth.CounterGeneration != 0 {
		t.Fatalf("unexpected counter fixture predecessor: state=%s generation=%d", creation.Latest.State, auth.CounterGeneration)
	}
	requestID := "counter-fixture-" + req.Identity.OperationID
	requestedSeq, err := AllocateCanonicalSequence(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	confirmedSeq, err := AllocateCanonicalSequence(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	requested := protocol.Record{
		Identity: req.Identity.Copy(), TransitionType: protocol.TransitionCounterAdvancementRequested,
		PriorState: protocol.StateIntentDurable, State: protocol.StateTPMAdvancementRequested,
		ExecutionAttempt: 1, ExecutionCount: 0, RecoveryOwner: req.Lease.RecoveryOwner,
		RecoveryGeneration: req.Lease.RecoveryGeneration, FencingGeneration: req.Identity.FencingGeneration,
		CounterRequestID: requestID, EvidenceDigest: "counter-request:" + requestID,
		EvidenceAssurance: protocol.AssuranceModelOnly,
	}
	requested = buildNextCanonicalTransition(requested, creation.Latest, requestedSeq)
	if err := protocol.ValidateTransition(creation.Latest.State, requested.State); err != nil {
		t.Fatal(err)
	}
	if err := requested.Validate(); err != nil {
		t.Fatal(err)
	}
	confirmed := protocol.Record{
		Identity: req.Identity.Copy(), TransitionType: protocol.TransitionCounterAdvancementConfirmed,
		PriorState: protocol.StateTPMAdvancementRequested, State: protocol.StateTPMAdvancementConfirmed,
		ExecutionAttempt: 1, ExecutionCount: 0, RecoveryOwner: req.Lease.RecoveryOwner,
		RecoveryGeneration: req.Lease.RecoveryGeneration, FencingGeneration: req.Identity.FencingGeneration,
		CounterGeneration: 1, CounterRequestID: requestID, EvidenceDigest: "counter-confirmed:" + requestID,
		EvidenceAssurance: protocol.AssuranceModelOnly,
	}
	confirmed = buildNextCanonicalTransition(confirmed, requested, confirmedSeq)
	if err := protocol.ValidateTransition(requested.State, confirmed.State); err != nil {
		t.Fatal(err)
	}
	if err := confirmed.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := insertStoredCanonicalRecord(ctx, tx, requested); err != nil {
		t.Fatal(err)
	}
	if err := insertStoredCanonicalRecord(ctx, tx, confirmed); err != nil {
		t.Fatal(err)
	}
	result, err := tx.ExecContext(ctx, `
UPDATE apex_operations
SET counter_generation = 1,
    latest_sequence = $2::numeric,
    latest_digest = $3,
    latest_state = $4,
    projection_version = projection_version + 2,
    updated_at = clock_timestamp()
WHERE operation_id = $1 AND latest_sequence = $5::numeric AND latest_digest = $6`,
		req.Identity.OperationID, fmt.Sprint(confirmed.JournalSequence), confirmed.RecordDigest,
		string(confirmed.State), fmt.Sprint(creation.Latest.JournalSequence), creation.Latest.RecordDigest)
	if err != nil {
		t.Fatal(err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		t.Fatalf("update fixture operation projection: affected=%d err=%v", affected, err)
	}
	if err := updateStoreTip(ctx, tx, store.highestSequence, confirmed); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyOperationCreation(ctx, db, req.Identity.OperationID)
	if err != nil {
		t.Fatalf("verify seeded counter prestate: %v", err)
	}
	if verified.Latest != confirmed {
		t.Fatal("seeded confirmed-counter state differs from verified canonical history")
	}
	return requested, confirmed
}

type executionAdmissionSnapshot struct {
	highest, canonicalAllocator, authorizationAllocator uint64
	tip, state, digest, outstanding                     string
	latestSequence                                      string
	authorizations, ledgers, idempotency, records       int
}

func readExecutionAdmissionSnapshot(t *testing.T, ctx context.Context, db *sql.DB, operationID, commandKey string) executionAdmissionSnapshot {
	t.Helper()
	high, tip, canonical := readGlobalState(t, db)
	var authAllocatorText, state, digest, outstanding, latestSequence string
	var authCount, ledgerCount, idemCount, recordCount int
	if err := db.QueryRowContext(ctx, `SELECT high_watermark::text FROM apex_sequence_allocators WHERE allocator_name='execution_authorization_id'`).Scan(&authAllocatorText); err != nil {
		t.Fatal(err)
	}
	authAllocator, err := parseUintField("execution authorization allocator", authAllocatorText)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT latest_state, COALESCE(latest_digest,''), COALESCE(outstanding_effect_id,''), latest_sequence::text FROM apex_operations WHERE operation_id=$1`, operationID).Scan(&state, &digest, &outstanding, &latestSequence); err != nil {
		t.Fatal(err)
	}
	for query, dest := range map[string]*int{
		`SELECT COUNT(*) FROM apex_execution_authorizations WHERE operation_id=$1`: &authCount,
		`SELECT COUNT(*) FROM apex_effect_ledger WHERE operation_id=$1`:            &ledgerCount,
		`SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id=$1`:        &recordCount,
	} {
		if err := db.QueryRowContext(ctx, query, operationID).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_scope=$1 AND command_key=$2`, t4CommandScope, commandKey).Scan(&idemCount); err != nil {
		t.Fatal(err)
	}
	return executionAdmissionSnapshot{
		highest: high, canonicalAllocator: canonical, authorizationAllocator: authAllocator,
		tip: tip, state: state, digest: digest, outstanding: outstanding, latestSequence: latestSequence,
		authorizations: authCount, ledgers: ledgerCount, idempotency: idemCount, records: recordCount,
	}
}

func assertExecutionAdmissionSnapshotEqual(t *testing.T, before, after executionAdmissionSnapshot) {
	t.Helper()
	if before != after {
		t.Fatalf("T4 store snapshot changed unexpectedly:\nbefore=%+v\nafter =%+v", before, after)
	}
}

func TestPostgreSQLIntegrationT4FirstAttemptCommitDuplicateAndIntegrity(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	createReq, _ := createForTransition(t, ctx, db, "t4commit")
	_, confirmed := seedConfirmedCounterPrestate(t, ctx, db, createReq)
	request := ExecutionAdmissionRequest{
		Identity: createReq.Identity, Owner: createReq.Lease.RecoveryOwner,
		RecoveryGeneration: createReq.Lease.RecoveryGeneration, FencingGeneration: createReq.Identity.FencingGeneration,
		ExpectedHeadSequence: confirmed.JournalSequence, ExpectedHeadDigest: confirmed.RecordDigest,
		CommandKey: "t4-key-" + createReq.Identity.OperationID,
	}
	before := readExecutionAdmissionSnapshot(t, ctx, db, createReq.Identity.OperationID, request.CommandKey)
	result, err := AdmitExecution(ctx, db, request)
	if err != nil || result.Outcome != Committed || result.Replayed {
		t.Fatalf("AdmitExecution: outcome=%s replayed=%v err=%v", result.Outcome, result.Replayed, err)
	}
	if result.Authorization.AuthorizationID == "" || result.Authorization.Consumed || result.Authorization.ConsumedJournalSequence != 0 ||
		result.Authorization.Identity != request.Identity {
		t.Fatalf("invalid authorization result: %+v", result.Authorization)
	}
	if result.Authorized.State != protocol.StateEffectAuthorized || result.Started.State != protocol.StateEffectStarted ||
		result.Authorized.JournalSequence != confirmed.JournalSequence+1 || result.Started.JournalSequence != result.Authorized.JournalSequence+1 ||
		result.Authorized.PreviousDigest != confirmed.RecordDigest || result.Started.PreviousDigest != result.Authorized.RecordDigest ||
		result.Authorized.RecordDigest != result.Authorized.Digest() || result.Started.RecordDigest != result.Started.Digest() ||
		result.Authorized.ExecutionAuthorizationID != result.Authorization.AuthorizationID || result.Started.ExecutionAuthorizationID != result.Authorization.AuthorizationID {
		t.Fatalf("invalid canonical T4 records: authorized=%+v started=%+v", result.Authorized, result.Started)
	}
	if result.Ledger.Status != protocol.EffectPending || result.Ledger.InvocationStarted || result.Ledger.ActualAttempt != 0 ||
		result.Ledger.ExecutionCount != 0 || result.Ledger.EffectObserved || result.Ledger.Committed || result.Ledger.AuthorizationRecord != result.Started.RecordDigest {
		t.Fatalf("invalid pending T4 ledger: %+v", result.Ledger)
	}
	if result.Ledger.Identity != request.Identity {
		t.Fatalf("ledger identity incomplete: got=%+v want=%+v", result.Ledger.Identity, request.Identity)
	}
	after := readExecutionAdmissionSnapshot(t, ctx, db, createReq.Identity.OperationID, request.CommandKey)
	if after.highest != before.highest+2 || after.canonicalAllocator != after.highest || after.authorizationAllocator != before.authorizationAllocator+1 ||
		after.state != string(protocol.StateEffectStarted) || after.digest != result.Started.RecordDigest || after.outstanding != request.Identity.ExternalEffectID ||
		after.authorizations != 1 || after.ledgers != 1 || after.idempotency != 1 || after.records != before.records+2 {
		t.Fatalf("T4 write set mismatch: before=%+v after=%+v", before, after)
	}
	verified, err := VerifyOperationCreation(ctx, db, request.Identity.OperationID)
	if err != nil {
		t.Fatalf("verify T4 canonical chain: %v", err)
	}
	if verified.Latest != result.Started || verified.Records[len(verified.Records)-2] != result.Authorized {
		t.Fatal("T4 records are not the verified canonical tail")
	}
	resolved, err := ResolveExecutionAdmission(ctx, db, request)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed || resolved.Started != result.Started {
		t.Fatalf("resolve T4: outcome=%s replayed=%v err=%v", resolved.Outcome, resolved.Replayed, err)
	}
	duplicate, err := AdmitExecution(ctx, db, request)
	if err != nil || duplicate.Outcome != Committed || !duplicate.Replayed || duplicate.Started != result.Started {
		t.Fatalf("T4 duplicate: outcome=%s replayed=%v err=%v", duplicate.Outcome, duplicate.Replayed, err)
	}
	otherKey := request
	otherKey.CommandKey = request.CommandKey + "-duplicate"
	duplicate, err = AdmitExecution(ctx, db, otherKey)
	if err != nil || duplicate.Outcome != Committed || !duplicate.Replayed || duplicate.Started != result.Started {
		t.Fatalf("T4 canonical duplicate with alternate command key: outcome=%s replayed=%v err=%v", duplicate.Outcome, duplicate.Replayed, err)
	}
	final := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey)
	if final != after {
		t.Fatalf("T4 replay changed committed write set: before=%+v after=%+v", after, final)
	}

	conflict := request
	conflict.Identity.EffectFingerprint = "different-fingerprint"
	res, err := AdmitExecution(ctx, db, conflict)
	if res.Outcome != NotCommitted || !errors.Is(err, ErrExecutionAdmissionConflict) {
		t.Fatalf("T4 conflicting command payload: outcome=%s err=%v", res.Outcome, err)
	}
	if got := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey); got != after {
		t.Fatal("conflicting T4 request mutated committed data")
	}
}

func TestPostgreSQLIntegrationT4RollbackAndUnknownResolution(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	createReq, _ := createForTransition(t, ctx, db, "t4rollback")
	_, confirmed := seedConfirmedCounterPrestate(t, ctx, db, createReq)
	request := ExecutionAdmissionRequest{
		Identity: createReq.Identity, Owner: createReq.Lease.RecoveryOwner,
		RecoveryGeneration: createReq.Lease.RecoveryGeneration, FencingGeneration: createReq.Identity.FencingGeneration,
		ExpectedHeadSequence: confirmed.JournalSequence, ExpectedHeadDigest: confirmed.RecordDigest,
		CommandKey: "t4-rollback-" + createReq.Identity.OperationID,
	}
	before := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey)
	_, normErr := normalizeExecutionAdmissionRequest(request)
	if normErr != nil {
		t.Fatal(normErr)
	}
	exec := executionAdmissionExecutor{
		commit:       defaultExecutionAdmissionExecutor.commit,
		beforeCommit: func(*sql.Tx) error { return errors.New("injected T4 pre-commit failure") },
	}
	rolled, err := admitExecutionWithExecutor(ctx, db, mustNormalizeExecutionAdmission(t, request), exec)
	if rolled.Outcome != NotCommitted || err == nil {
		t.Fatalf("T4 injected rollback: outcome=%s err=%v", rolled.Outcome, err)
	}
	assertExecutionAdmissionSnapshotEqual(t, before, readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey))
	resolved, err := ResolveExecutionAdmission(ctx, db, request)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve rolled-back T4: outcome=%s err=%v", resolved.Outcome, err)
	}

	commitCalls := 0
	lostAfterCommit := executionAdmissionExecutor{
		commit: func(tx *sql.Tx) error {
			commitCalls++
			if err := tx.Commit(); err != nil {
				return err
			}
			return errors.New("simulated lost T4 commit acknowledgement")
		},
	}
	unknown, err := admitExecutionWithExecutor(ctx, db, mustNormalizeExecutionAdmission(t, request), lostAfterCommit)
	if unknown.Outcome != Unknown || err == nil || commitCalls != 1 {
		t.Fatalf("T4 lost acknowledgement: outcome=%s err=%v calls=%d", unknown.Outcome, err, commitCalls)
	}
	resolved, err = ResolveExecutionAdmission(ctx, db, request)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed {
		t.Fatalf("resolve committed T4 UNKNOWN: outcome=%s replayed=%v err=%v", resolved.Outcome, resolved.Replayed, err)
	}
	afterCommit := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey)
	if afterCommit.highest != before.highest+2 || afterCommit.authorizations != 1 || afterCommit.ledgers != 1 || afterCommit.idempotency != 1 {
		t.Fatalf("T4 post-UNKNOWN write set incomplete: %+v", afterCommit)
	}

	createBefore, _ := createForTransition(t, ctx, db, "t4unknownbefore")
	_, confirmedBefore := seedConfirmedCounterPrestate(t, ctx, db, createBefore)
	beforeRequest := ExecutionAdmissionRequest{
		Identity: createBefore.Identity, Owner: createBefore.Lease.RecoveryOwner,
		RecoveryGeneration: createBefore.Lease.RecoveryGeneration, FencingGeneration: createBefore.Identity.FencingGeneration,
		ExpectedHeadSequence: confirmedBefore.JournalSequence, ExpectedHeadDigest: confirmedBefore.RecordDigest,
		CommandKey: "t4-unknown-before-" + createBefore.Identity.OperationID,
	}
	beforeSnapshot := readExecutionAdmissionSnapshot(t, ctx, db, beforeRequest.Identity.OperationID, beforeRequest.CommandKey)
	unknownBefore := executionAdmissionExecutor{commit: func(*sql.Tx) error { return errors.New("lost T4 acknowledgement before commit") }}
	unknownResult, err := admitExecutionWithExecutor(ctx, db, mustNormalizeExecutionAdmission(t, beforeRequest), unknownBefore)
	if unknownResult.Outcome != Unknown || err == nil {
		t.Fatalf("T4 pre-commit lost acknowledgement: outcome=%s err=%v", unknownResult.Outcome, err)
	}
	resolved, err = ResolveExecutionAdmission(ctx, db, beforeRequest)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve absent T4 UNKNOWN: outcome=%s err=%v", resolved.Outcome, err)
	}
	assertExecutionAdmissionSnapshotEqual(t, beforeSnapshot, readExecutionAdmissionSnapshot(t, ctx, db, beforeRequest.Identity.OperationID, beforeRequest.CommandKey))
}

func TestPostgreSQLIntegrationT4ConcurrentRequestsAndRejections(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	createReq, _ := createForTransition(t, ctx, db, "t4concurrent")
	_, confirmed := seedConfirmedCounterPrestate(t, ctx, db, createReq)
	request := ExecutionAdmissionRequest{
		Identity: createReq.Identity, Owner: createReq.Lease.RecoveryOwner,
		RecoveryGeneration: createReq.Lease.RecoveryGeneration, FencingGeneration: createReq.Identity.FencingGeneration,
		ExpectedHeadSequence: confirmed.JournalSequence, ExpectedHeadDigest: confirmed.RecordDigest,
		CommandKey: "t4-concurrent-" + createReq.Identity.OperationID,
	}
	staleOwner := request
	staleOwner.CommandKey += "-stale-owner"
	staleOwner.Owner = "stale-owner"
	staleSnapshot := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, staleOwner.CommandKey)
	if result, err := AdmitExecution(ctx, db, staleOwner); result.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleOwner) {
		t.Fatalf("stale owner T4 admission: outcome=%s err=%v", result.Outcome, err)
	}
	assertExecutionAdmissionSnapshotEqual(t, staleSnapshot, readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, staleOwner.CommandKey))

	staleFence := request
	staleFence.FencingGeneration++
	staleFence.CommandKey += "-stale-fence"
	if result, err := AdmitExecution(ctx, db, staleFence); result.Outcome != NotCommitted || !errors.Is(err, protocol.ErrStaleFencing) {
		t.Fatalf("stale fencing T4 admission: outcome=%s err=%v", result.Outcome, err)
	}

	staleHead := request
	staleHead.CommandKey += "-stale-head"
	staleHead.ExpectedHeadSequence++
	staleHeadSnapshot := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, staleHead.CommandKey)
	if result, err := AdmitExecution(ctx, db, staleHead); result.Outcome != NotCommitted || !errors.Is(err, ErrStaleHead) {
		t.Fatalf("stale head T4 admission: outcome=%s err=%v", result.Outcome, err)
	}
	assertExecutionAdmissionSnapshotEqual(t, staleHeadSnapshot, readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, staleHead.CommandKey))

	const workers = 12
	results := make(chan ExecutionAdmissionResult, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := AdmitExecution(ctx, db, request)
			results <- result
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	var authID, startDigest string
	for result := range results {
		if err := <-errs; err != nil || result.Outcome != Committed {
			t.Fatalf("concurrent T4 result: outcome=%s err=%v", result.Outcome, err)
		}
		if authID == "" {
			authID, startDigest = result.Authorization.AuthorizationID, result.Started.RecordDigest
		}
		if result.Authorization.AuthorizationID != authID || result.Started.RecordDigest != startDigest {
			t.Fatal("concurrent T4 requests returned different admission winners")
		}
	}
	snapshot := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey)
	if snapshot.authorizations != 1 || snapshot.ledgers != 1 || snapshot.records != 6 || snapshot.highest != confirmed.JournalSequence+2 {
		t.Fatalf("concurrent T4 requests produced duplicate writes: %+v", snapshot)
	}

	unsupportedRetry := request
	unsupportedRetry.RetryAuthorizationID = "retry-auth-forbidden"
	beforeUnsupported := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey)
	if result, err := AdmitExecution(ctx, db, unsupportedRetry); result.Outcome != NotCommitted || !errors.Is(err, ErrUnsupportedLifecycleOperation) {
		t.Fatalf("retry admission was not rejected: outcome=%s err=%v", result.Outcome, err)
	}
	assertExecutionAdmissionSnapshotEqual(t, beforeUnsupported, readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey))

	// Verify unsupported retry rejection is pre-transaction, not merely rollback.
	if result, err := AdmitExecution(ctx, nil, unsupportedRetry); result.Outcome != NotCommitted || !errors.Is(err, ErrUnsupportedLifecycleOperation) {
		t.Fatalf("retry request with nil DB: outcome=%s err=%v", result.Outcome, err)
	}
}

func TestPostgreSQLIntegrationT4StaleStateAndProjectionCorruption(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	createReq, created := createForTransition(t, ctx, db, "t4stale")
	request := ExecutionAdmissionRequest{
		Identity: createReq.Identity, Owner: createReq.Lease.RecoveryOwner,
		RecoveryGeneration: createReq.Lease.RecoveryGeneration, FencingGeneration: createReq.Identity.FencingGeneration,
		ExpectedHeadSequence: created.Record.JournalSequence, ExpectedHeadDigest: created.Record.RecordDigest,
		CommandKey: "t4-stale-state-" + createReq.Identity.OperationID,
	}
	before := readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey)
	if result, err := AdmitExecution(ctx, db, request); result.Outcome != NotCommitted || !errors.Is(err, protocol.ErrInvalidTransition) {
		t.Fatalf("T4 accepted non-confirmed state: outcome=%s err=%v", result.Outcome, err)
	}
	assertExecutionAdmissionSnapshotEqual(t, before, readExecutionAdmissionSnapshot(t, ctx, db, request.Identity.OperationID, request.CommandKey))

	// T4 projection corruption is detected during authoritative T4 resolution.
	createReady, _ := createForTransition(t, ctx, db, "t4projection")
	_, confirmed := seedConfirmedCounterPrestate(t, ctx, db, createReady)
	readyRequest := ExecutionAdmissionRequest{
		Identity: createReady.Identity, Owner: createReady.Lease.RecoveryOwner,
		RecoveryGeneration: createReady.Lease.RecoveryGeneration, FencingGeneration: createReady.Identity.FencingGeneration,
		ExpectedHeadSequence: confirmed.JournalSequence, ExpectedHeadDigest: confirmed.RecordDigest,
		CommandKey: "t4-projection-" + createReady.Identity.OperationID,
	}
	committed, err := AdmitExecution(ctx, db, readyRequest)
	if err != nil || committed.Outcome != Committed {
		t.Fatalf("T4 projection fixture admission: outcome=%s err=%v", committed.Outcome, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE apex_operations SET outstanding_effect_id='forged-effect' WHERE operation_id=$1`, readyRequest.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	if resolved, err := ResolveExecutionAdmission(ctx, db, readyRequest); resolved.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("forged outstanding-effect projection accepted: outcome=%s err=%v", resolved.Outcome, err)
	}
}

func mustNormalizeExecutionAdmission(t *testing.T, req ExecutionAdmissionRequest) normalizedExecutionAdmission {
	t.Helper()
	norm, err := normalizeExecutionAdmissionRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	return norm
}
