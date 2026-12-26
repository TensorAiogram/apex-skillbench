package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

var integrationIDCounter uint64

func integrationDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("APEX_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("APEX_POSTGRES_TEST_DSN not configured")
	}
	if os.Getenv("APEX_POSTGRES_TEST_ALLOW_DESTRUCTIVE") != "1" {
		t.Skip("live PostgreSQL test requires APEX_POSTGRES_TEST_ALLOW_DESTRUCTIVE=1")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := Open(ctx, Config{
		DSN:          dsn,
		MaxOpenConns: 32,
		MaxIdleConns: 16,
	})
	if err != nil {
		t.Fatalf("open PostgreSQL: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations := testMigrations(t)
	if err := ApplyMigrations(ctx, db, migrations); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if err := VerifyAppliedMigrations(ctx, db, migrations); err != nil {
		t.Fatalf("verify migrations: %v", err)
	}
	var version string
	if err := db.QueryRowContext(ctx, `SHOW server_version`).Scan(&version); err != nil {
		t.Fatalf("query PostgreSQL version: %v", err)
	}
	t.Logf("PostgreSQL server version: %s", version)
	return db
}

func uniqueIntegrationID(prefix string) string {
	n := atomic.AddUint64(&integrationIDCounter, 1)
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), n)
}

func sampleCreation(t *testing.T, opID string) CreateOperationRequest {
	t.Helper()
	return CreateOperationRequest{
		Identity: protocol.OperationIdentity{
			AttemptID:         "attempt-" + opID,
			OperationID:       opID,
			ExternalEffectID:  "effect-" + opID,
			IdempotencyKey:    "idem-" + opID,
			EffectFingerprint: "fingerprint-" + opID,
			IntentDigest:      "intent-" + opID,
			ProtocolEpoch:     1,
			FencingGeneration: 1,
		},
		Lease: protocol.Lease{
			RecoveryOwner:      "owner-" + opID,
			RecoveryGeneration: 1,
		},
		TransactionID: "tx-" + opID,
	}
}

func readGlobalState(t *testing.T, db *sql.DB) (uint64, string, uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var highText string
	var tip sql.NullString
	if err := db.QueryRowContext(ctx, `
SELECT journal_highest_sequence::text, journal_global_tip_digest
FROM apex_store_state WHERE singleton = TRUE`).Scan(&highText, &tip); err != nil {
		t.Fatal(err)
	}
	high, err := parseUintField("journal_highest_sequence", highText)
	if err != nil {
		t.Fatal(err)
	}
	var allocText string
	if err := db.QueryRowContext(ctx, `
SELECT high_watermark::text
FROM apex_sequence_allocators
WHERE allocator_name = 'canonical_journal_sequence'`).Scan(&allocText); err != nil {
		t.Fatal(err)
	}
	alloc, err := parseUintField("high_watermark", allocText)
	if err != nil {
		t.Fatal(err)
	}
	tipDigest := ""
	if tip.Valid {
		tipDigest = tip.String
	}
	return high, tipDigest, alloc
}

func TestPostgreSQLIntegrationT1CommitAndReadBack(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	beforeHigh, beforeTip, _ := readGlobalState(t, db)
	req := sampleCreation(t, uniqueIntegrationID("t1commit"))
	result, err := CreateOperation(ctx, db, req)
	if err != nil {
		t.Fatalf("CreateOperation: %v (outcome=%s)", err, result.Outcome)
	}
	if result.Outcome != Committed || result.Replayed {
		t.Fatalf("unexpected result: outcome=%s replayed=%v", result.Outcome, result.Replayed)
	}
	record := result.Record
	if record.State != protocol.StateIntentDurable || record.TransitionType != protocol.TransitionIntentDurable {
		t.Fatalf("unexpected committed record state/type: %s/%s", record.State, record.TransitionType)
	}
	if record.PriorState != protocol.StatePrepared {
		t.Fatalf("prior state = %q, want PREPARED", record.PriorState)
	}
	if record.ExecutionAttempt != 1 || record.ExecutionCount != 0 {
		t.Fatalf("attempt/count = %d/%d", record.ExecutionAttempt, record.ExecutionCount)
	}
	if record.EvidenceAssurance != protocol.AssuranceModelOnly || record.EvidenceDigest != req.Identity.Digest() {
		t.Fatalf("unexpected evidence binding: assurance=%q evidence=%q", record.EvidenceAssurance, record.EvidenceDigest)
	}
	if record.JournalSequence != beforeHigh+2 {
		t.Fatalf("intent sequence = %d, want %d", record.JournalSequence, beforeHigh+2)
	}
	if record.RecordDigest != record.Digest() {
		t.Fatal("record digest does not match source v1 digest")
	}

	creation, err := VerifyOperationCreation(ctx, db, req.Identity.OperationID)
	if err != nil {
		t.Fatalf("VerifyOperationCreation: %v", err)
	}
	if len(creation.Records) != 2 {
		t.Fatalf("records length = %d, want 2", len(creation.Records))
	}
	if creation.Prepared.JournalSequence != beforeHigh+1 || creation.Intent.JournalSequence != beforeHigh+2 {
		t.Fatalf("sequences = %d/%d", creation.Prepared.JournalSequence, creation.Intent.JournalSequence)
	}
	if creation.Prepared.PreviousDigest != beforeTip {
		t.Fatalf("prepared previous digest = %q, want %q", creation.Prepared.PreviousDigest, beforeTip)
	}
	if creation.Intent.PreviousDigest != creation.Prepared.RecordDigest {
		t.Fatal("INTENT_DURABLE does not link to PREPARED digest")
	}
	if creation.Identity != req.Identity || creation.Lease != req.Lease {
		t.Fatalf("read-back identity/lease mismatch: %+v %+v", creation.Identity, creation.Lease)
	}

	afterHigh, afterTip, afterAlloc := readGlobalState(t, db)
	if afterHigh != beforeHigh+2 || afterAlloc != beforeHigh+2 || afterTip != creation.Intent.RecordDigest {
		t.Fatalf("global state mismatch: high=%d alloc=%d tip=%q", afterHigh, afterAlloc, afterTip)
	}

	var (
		latestState, latestDigest, latestSeqText string
		budgetMax, budgetCurrent, counterGenText string
		terminal, projectionCurrent              bool
		projectionVersion                        int64
	)
	if err := db.QueryRowContext(ctx, `
SELECT latest_state, latest_digest, latest_sequence::text,
       reconciliation_budget_maximum::text, reconciliation_budget_current::text,
       counter_generation::text, terminal, projection_version, projection_current
FROM apex_operations WHERE operation_id = $1`, req.Identity.OperationID).Scan(
		&latestState, &latestDigest, &latestSeqText,
		&budgetMax, &budgetCurrent, &counterGenText,
		&terminal, &projectionVersion, &projectionCurrent,
	); err != nil {
		t.Fatal(err)
	}
	if latestState != string(protocol.StateIntentDurable) ||
		latestDigest != creation.Intent.RecordDigest ||
		latestSeqText != fmt.Sprint(creation.Intent.JournalSequence) ||
		budgetMax != "3" || budgetCurrent != "0" || counterGenText != "0" ||
		terminal || !projectionCurrent || projectionVersion != 1 {
		t.Fatalf("operation authority mismatch: state=%s digest=%s seq=%s budget=%s/%s counter=%s terminal=%v projection=%d/%v",
			latestState, latestDigest, latestSeqText, budgetMax, budgetCurrent, counterGenText, terminal, projectionVersion, projectionCurrent)
	}

	var (
		payloadHex, payloadSHA, recordDigestText string
		previousText                             sql.NullString
		formatVersion                            int64
		algorithmID                              string
	)
	if err := db.QueryRowContext(ctx, `
SELECT payload_canonical_hex, payload_canonical_sha256, record_digest,
       previous_digest, record_format_version, digest_algorithm_id
FROM apex_canonical_records
WHERE operation_id = $1 AND journal_sequence = $2::numeric`,
		req.Identity.OperationID, fmt.Sprint(creation.Prepared.JournalSequence),
	).Scan(&payloadHex, &payloadSHA, &recordDigestText, &previousText, &formatVersion, &algorithmID); err != nil {
		t.Fatal(err)
	}
	storedPrevious := ""
	if previousText.Valid {
		storedPrevious = previousText.String
	}
	expectedPrevious := beforeTip
	if expectedPrevious == "" {
		if previousText.Valid {
			t.Fatalf("genesis previous_digest should be NULL, got %q", previousText.String)
		}
	} else if !previousText.Valid {
		t.Fatalf("PREPARED previous_digest is NULL, want %q", expectedPrevious)
	}
	encoded := EncodeCanonicalRecord(creation.Prepared)
	if payloadHex != fmt.Sprintf("%x", encoded) || payloadSHA != canonicalPayloadSHA256(encoded) ||
		recordDigestText != creation.Prepared.RecordDigest || storedPrevious != expectedPrevious ||
		formatVersion != RecordFormatVersion || algorithmID != DigestAlgorithmID {
		t.Fatalf("stored canonical payload/envelope mismatch")
	}

	var outcome, operationID, idemSeq, idemDigest string
	if err := db.QueryRowContext(ctx, `
SELECT outcome, operation_id, journal_sequence::text, record_digest
FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2`, t1CommandScope, req.Identity.OperationID).Scan(
		&outcome, &operationID, &idemSeq, &idemDigest,
	); err != nil {
		t.Fatal(err)
	}
	if outcome != string(Committed) || operationID != req.Identity.OperationID ||
		idemSeq != fmt.Sprint(creation.Intent.JournalSequence) || idemDigest != creation.Intent.RecordDigest {
		t.Fatalf("idempotency outcome mismatch: %s %s %s %s", outcome, operationID, idemSeq, idemDigest)
	}

	resolved, err := ResolveCreateOperation(ctx, db, req)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed || resolved.Record != creation.Intent {
		t.Fatalf("resolve committed: outcome=%s replayed=%v err=%v record=%+v", resolved.Outcome, resolved.Replayed, err, resolved.Record)
	}
}

func TestPostgreSQLIntegrationT1RollbackAndValidation(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	beforeHigh, beforeTip, _ := readGlobalState(t, db)

	bad := sampleCreation(t, uniqueIntegrationID("t1bad"))
	bad.Identity.AttemptID = ""
	if res, err := CreateOperation(ctx, db, bad); res.Outcome != NotCommitted || err == nil {
		t.Fatalf("invalid request result=%s err=%v, want NOT_COMMITTED error", res.Outcome, err)
	}

	conflictReq := sampleCreation(t, uniqueIntegrationID("t1conflict"))
	if res, err := CreateOperation(ctx, db, conflictReq); err != nil || res.Outcome != Committed {
		t.Fatalf("initial create failed: outcome=%s err=%v", res.Outcome, err)
	}
	highAfterCreate, tipAfterCreate, _ := readGlobalState(t, db)
	conflicting := conflictReq
	conflicting.TransactionID = conflictReq.TransactionID + "-conflict"
	conflicting.Lease.RecoveryOwner = "different-owner"
	if res, err := CreateOperation(ctx, db, conflicting); res.Outcome != NotCommitted || !errors.Is(err, ErrOperationConflict) {
		t.Fatalf("conflicting identity result=%s err=%v, want NOT_COMMITTED ErrOperationConflict", res.Outcome, err)
	}
	afterConflictHigh, afterConflictTip, _ := readGlobalState(t, db)
	if afterConflictHigh != highAfterCreate || afterConflictTip != tipAfterCreate {
		t.Fatal("conflicting operation changed global sequence state")
	}

	rollbackReq := sampleCreation(t, uniqueIntegrationID("t1rollback"))
	exec := t1Executor{
		commit: defaultT1Executor.commit,
		beforeCommit: func(*sql.Tx) error {
			return errors.New("injected pre-commit failure")
		},
	}
	res, err := createOperationWithExecutor(ctx, db, rollbackReq, exec)
	if res.Outcome != NotCommitted || err == nil {
		t.Fatalf("pre-commit failure result=%s err=%v, want NOT_COMMITTED error", res.Outcome, err)
	}
	afterRollbackHigh, afterRollbackTip, _ := readGlobalState(t, db)
	if afterRollbackHigh != highAfterCreate || afterRollbackTip != tipAfterCreate {
		t.Fatalf("rollback changed global state: high=%d tip=%q", afterRollbackHigh, afterRollbackTip)
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM apex_operations WHERE operation_id = $1`,
		`SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id = $1`,
		`SELECT COUNT(*) FROM apex_idempotency_outcomes WHERE command_key = $1`,
	} {
		var count int
		if err := db.QueryRowContext(ctx, query, rollbackReq.Identity.OperationID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("rollback left %d rows for query %s", count, query)
		}
	}
	resolved, err := ResolveCreateOperation(ctx, db, rollbackReq)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve rolled back operation: outcome=%s err=%v", resolved.Outcome, err)
	}
	retry, err := CreateOperation(ctx, db, rollbackReq)
	if err != nil || retry.Outcome != Committed || retry.Replayed {
		t.Fatalf("retry after NOT_COMMITTED failed: outcome=%s replayed=%v err=%v", retry.Outcome, retry.Replayed, err)
	}
	if _, err := VerifyOperationCreation(ctx, db, rollbackReq.Identity.OperationID); err != nil {
		t.Fatal(err)
	}

	_ = beforeHigh
	_ = beforeTip
}

func TestPostgreSQLIntegrationT1DuplicateHandling(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req := sampleCreation(t, uniqueIntegrationID("t1dup"))
	first, err := CreateOperation(ctx, db, req)
	if err != nil || first.Outcome != Committed || first.Replayed {
		t.Fatalf("first create: outcome=%s replayed=%v err=%v", first.Outcome, first.Replayed, err)
	}
	highAfterFirst, _, _ := readGlobalState(t, db)

	duplicate := req
	duplicate.TransactionID = req.TransactionID + "-duplicate"
	second, err := CreateOperation(ctx, db, duplicate)
	if err != nil || second.Outcome != Committed || !second.Replayed {
		t.Fatalf("duplicate create: outcome=%s replayed=%v err=%v", second.Outcome, second.Replayed, err)
	}
	if second.Record != first.Record {
		t.Fatal("duplicate create returned a different record")
	}
	highAfterDuplicate, _, _ := readGlobalState(t, db)
	if highAfterDuplicate != highAfterFirst {
		t.Fatalf("duplicate advanced sequence: %d -> %d", highAfterFirst, highAfterDuplicate)
	}
	var count int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id = $1`, req.Identity.OperationID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("canonical record count = %d, want 2", count)
	}

	conflict := req
	conflict.TransactionID = req.TransactionID + "-conflict"
	conflict.Identity.IntentDigest = "changed-intent"
	res, err := CreateOperation(ctx, db, conflict)
	if res.Outcome != NotCommitted || !errors.Is(err, ErrOperationConflict) {
		t.Fatalf("conflicting duplicate: outcome=%s err=%v", res.Outcome, err)
	}
	highAfterConflict, _, _ := readGlobalState(t, db)
	if highAfterConflict != highAfterFirst {
		t.Fatal("conflicting duplicate advanced sequence")
	}
}

func TestPostgreSQLIntegrationT1ConcurrentSameIdentity(t *testing.T) {
	db := integrationDB(t)
	beforeHigh, _, _ := readGlobalState(t, db)
	req := sampleCreation(t, uniqueIntegrationID("t1concurrent"))

	const workers = 8
	type outcome struct {
		result CreateOperationResult
		err    error
	}
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := req
			r.TransactionID = fmt.Sprintf("%s-%d", req.TransactionID, i)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := CreateOperation(ctx, db, r)
			results <- outcome{result: res, err: err}
		}(i)
	}
	wg.Wait()
	close(results)
	winnerCount := 0
	var committedRecord protocol.Record
	for r := range results {
		if r.err != nil || r.result.Outcome != Committed {
			t.Fatalf("concurrent same-identity result: outcome=%s replayed=%v err=%v", r.result.Outcome, r.result.Replayed, r.err)
		}
		if !r.result.Replayed {
			winnerCount++
			committedRecord = r.result.Record
		}
		if committedRecord.RecordDigest != "" && r.result.Record.RecordDigest != committedRecord.RecordDigest {
			t.Fatal("concurrent results have different record digests")
		}
	}
	if winnerCount != 1 {
		t.Fatalf("winner count = %d, want 1", winnerCount)
	}
	afterHigh, _, _ := readGlobalState(t, db)
	if afterHigh != beforeHigh+2 {
		t.Fatalf("sequence advanced by %d, want 2", afterHigh-beforeHigh)
	}
	var recordCount int
	if err := db.QueryRowContext(context.Background(), `
SELECT COUNT(*) FROM apex_canonical_records WHERE operation_id = $1`, req.Identity.OperationID).Scan(&recordCount); err != nil {
		t.Fatal(err)
	}
	if recordCount != 2 {
		t.Fatalf("record count = %d, want 2", recordCount)
	}
	if _, err := VerifyOperationCreation(context.Background(), db, req.Identity.OperationID); err != nil {
		t.Fatal(err)
	}

	// Concurrent conflicting identities for one operation ID: exactly one wins.
	conflictHighBefore, _, _ := readGlobalState(t, db)
	conflictBase := sampleCreation(t, uniqueIntegrationID("t1concurrent-conflict"))
	conflictResults := make(chan outcome, workers)
	for i := 0; i < workers; i++ {
		// Share the same operation ID but use distinct identity fields.
		r := conflictBase
		r.Identity = conflictBase.Identity
		r.Identity.IntentDigest = fmt.Sprintf("conflicting-intent-%d", i)
		r.TransactionID = fmt.Sprintf("%s-%d", conflictBase.TransactionID, i)
		wg.Add(1)
		go func(r CreateOperationRequest) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := CreateOperation(ctx, db, r)
			conflictResults <- outcome{result: res, err: err}
		}(r)
	}
	wg.Wait()
	close(conflictResults)
	conflictWinners := 0
	for r := range conflictResults {
		switch r.result.Outcome {
		case Committed:
			if r.err != nil || r.result.Replayed {
				t.Fatalf("unexpected committed conflict result: %+v err=%v", r.result, r.err)
			}
			conflictWinners++
		case NotCommitted:
			if !errors.Is(r.err, ErrOperationConflict) {
				t.Fatalf("loser error = %v, want ErrOperationConflict", r.err)
			}
		default:
			t.Fatalf("unexpected conflict outcome=%s err=%v", r.result.Outcome, r.err)
		}
	}
	if conflictWinners != 1 {
		t.Fatalf("conflict winners = %d, want 1", conflictWinners)
	}
	conflictHighAfter, _, _ := readGlobalState(t, db)
	if conflictHighAfter != conflictHighBefore+2 {
		t.Fatalf("conflicting concurrent creation advanced sequence by %d, want 2", conflictHighAfter-conflictHighBefore)
	}
}

func TestPostgreSQLIntegrationT1ConcurrentCanonicalSequenceAllocation(t *testing.T) {
	db := integrationDB(t)
	beforeHigh, _, _ := readGlobalState(t, db)

	const workers = 10
	reqs := make([]CreateOperationRequest, workers)
	for i := range reqs {
		reqs[i] = sampleCreation(t, uniqueIntegrationID(fmt.Sprintf("t1seq-%d", i)))
	}
	type outcome struct {
		req    CreateOperationRequest
		result CreateOperationResult
		err    error
	}
	results := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := range reqs {
		wg.Add(1)
		go func(r CreateOperationRequest) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := CreateOperation(ctx, db, r)
			results <- outcome{req: r, result: res, err: err}
		}(reqs[i])
	}
	wg.Wait()
	close(results)
	sequences := make([]uint64, 0, workers)
	for r := range results {
		if r.err != nil || r.result.Outcome != Committed || r.result.Replayed {
			t.Fatalf("concurrent create failed: outcome=%s replayed=%v err=%v", r.result.Outcome, r.result.Replayed, r.err)
		}
		sequences = append(sequences, r.result.Record.JournalSequence)
	}
	sort.Slice(sequences, func(i, j int) bool { return sequences[i] < sequences[j] })
	for i, seq := range sequences {
		want := beforeHigh + uint64(2*(i+1))
		if seq != want {
			t.Fatalf("sorted intent sequence[%d] = %d, want %d", i, seq, want)
		}
	}
	afterHigh, _, afterAlloc := readGlobalState(t, db)
	wantHigh := beforeHigh + uint64(2*workers)
	if afterHigh != wantHigh || afterAlloc != wantHigh {
		t.Fatalf("global high/allocator = %d/%d, want %d", afterHigh, afterAlloc, wantHigh)
	}

	ctx := context.Background()
	rows, err := db.QueryContext(ctx, `
SELECT journal_sequence::text, record_digest
FROM apex_canonical_records
WHERE journal_sequence BETWEEN $1::numeric AND $2::numeric
ORDER BY apex_canonical_records.journal_sequence ASC`,
		fmt.Sprint(beforeHigh+1), fmt.Sprint(wantHigh))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var seqs []uint64
	for rows.Next() {
		var seqText, digest string
		if err := rows.Scan(&seqText, &digest); err != nil {
			t.Fatal(err)
		}
		seq, err := parseUintField("journal_sequence", seqText)
		if err != nil {
			t.Fatal(err)
		}
		if !isLowerHexDigest(digest) {
			t.Fatalf("malformed digest at sequence %d", seq)
		}
		seqs = append(seqs, seq)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(seqs) != 2*workers {
		t.Fatalf("global canonical records in range = %d, want %d", len(seqs), 2*workers)
	}
	for i, seq := range seqs {
		want := beforeHigh + uint64(i+1)
		if seq != want {
			t.Fatalf("global sequence gap/duplicate at index %d: got %d want %d", i, seq, want)
		}
	}
	for _, req := range reqs {
		if _, err := VerifyOperationCreation(ctx, db, req.Identity.OperationID); err != nil {
			t.Fatalf("verify %s: %v", req.Identity.OperationID, err)
		}
	}
}

func TestPostgreSQLIntegrationT1UncertainCommitHandling(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Simulate a lost acknowledgement after the durable commit actually happened.
	commitHighBefore, _, _ := readGlobalState(t, db)
	reqAfterCommit := sampleCreation(t, uniqueIntegrationID("t1unknown-after"))
	commitCalls := 0
	afterCommitExec := t1Executor{
		commit: func(tx *sql.Tx) error {
			commitCalls++
			if err := tx.Commit(); err != nil {
				return err
			}
			return errors.New("simulated lost commit acknowledgement")
		},
	}
	res, err := createOperationWithExecutor(ctx, db, reqAfterCommit, afterCommitExec)
	if res.Outcome != Unknown || err == nil {
		t.Fatalf("lost-ack result: outcome=%s err=%v, want UNKNOWN error", res.Outcome, err)
	}
	if commitCalls != 1 {
		t.Fatalf("commit calls = %d, want 1 (no unsafe retry after UNKNOWN)", commitCalls)
	}
	afterCommitHigh, _, _ := readGlobalState(t, db)
	if afterCommitHigh != commitHighBefore+2 {
		t.Fatal("durable commit after lost acknowledgement was not present")
	}
	if _, err := VerifyOperationCreation(ctx, db, reqAfterCommit.Identity.OperationID); err != nil {
		t.Fatalf("committed creation set not readable after UNKNOWN: %v", err)
	}
	resolved, err := ResolveCreateOperation(ctx, db, reqAfterCommit)
	if err != nil || resolved.Outcome != Committed || !resolved.Replayed {
		t.Fatalf("resolve after lost ack: outcome=%s replayed=%v err=%v", resolved.Outcome, resolved.Replayed, err)
	}
	duplicate, err := CreateOperation(ctx, db, reqAfterCommit)
	if err != nil || duplicate.Outcome != Committed || !duplicate.Replayed {
		t.Fatalf("duplicate after resolved commit: outcome=%s replayed=%v err=%v", duplicate.Outcome, duplicate.Replayed, err)
	}
	stillHigh, _, _ := readGlobalState(t, db)
	if stillHigh != afterCommitHigh {
		t.Fatal("duplicate after UNKNOWN resolution advanced sequence")
	}

	// Simulate a lost acknowledgement where the transaction did not commit.
	beforeCommitHigh, _, _ := readGlobalState(t, db)
	reqBeforeCommit := sampleCreation(t, uniqueIntegrationID("t1unknown-before"))
	beforeCommitCalls := 0
	beforeCommitExec := t1Executor{
		commit: func(*sql.Tx) error {
			beforeCommitCalls++
			return errors.New("simulated lost acknowledgement before commit")
		},
	}
	res, err = createOperationWithExecutor(ctx, db, reqBeforeCommit, beforeCommitExec)
	if res.Outcome != Unknown || err == nil {
		t.Fatalf("uncommitted lost-ack result: outcome=%s err=%v, want UNKNOWN error", res.Outcome, err)
	}
	if beforeCommitCalls != 1 {
		t.Fatalf("commit calls = %d, want 1", beforeCommitCalls)
	}
	stillBefore, _, _ := readGlobalState(t, db)
	if stillBefore != beforeCommitHigh {
		t.Fatal("uncommitted simulated failure changed global state")
	}
	resolved, err = ResolveCreateOperation(ctx, db, reqBeforeCommit)
	if err != nil || resolved.Outcome != NotCommitted {
		t.Fatalf("resolve absent outcome: outcome=%s err=%v", resolved.Outcome, err)
	}
	retry := reqBeforeCommit
	retry.TransactionID += "-retry"
	committed, err := CreateOperation(ctx, db, retry)
	if err != nil || committed.Outcome != Committed || committed.Replayed {
		t.Fatalf("retry after resolved NOT_COMMITTED: outcome=%s replayed=%v err=%v", committed.Outcome, committed.Replayed, err)
	}
	afterRetryHigh, _, _ := readGlobalState(t, db)
	if afterRetryHigh != beforeCommitHigh+2 {
		t.Fatal("retry did not commit exactly two sequences")
	}
}

func TestPostgreSQLIntegrationMigrationApplicationAndIntegrity(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	migrations := testMigrations(t)
	if err := ApplyMigrations(ctx, db, migrations); err != nil {
		t.Fatalf("idempotent reapply failed: %v", err)
	}
	if err := VerifyAppliedMigrations(ctx, db, migrations); err != nil {
		t.Fatalf("verify after reapply: %v", err)
	}

	tampered := migrations[0]
	tampered.Checksum = strings.Repeat("0", 64)
	if err := ApplyMigrations(ctx, db, []Migration{tampered}); err == nil {
		t.Fatal("tampered migration checksum was accepted")
	}
	renamed := migrations[1]
	renamed.Name = "other"
	if err := ApplyMigrations(ctx, db, []Migration{renamed}); err == nil {
		t.Fatal("conflicting migration name was accepted")
	}
	if err := VerifyAppliedMigrations(ctx, db, []Migration{tampered}); err == nil {
		t.Fatal("verify accepted mismatched migration checksum")
	}
	future := Migration{Version: 4, Name: "future", Checksum: strings.Repeat("b", 64), SQL: "SELECT 1"}
	if err := VerifyAppliedMigrations(ctx, db, append(append([]Migration{}, migrations...), future)); err == nil {
		t.Fatal("verify accepted unsupported/unapplied future migration")
	}

	var count int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_schema_migrations
WHERE version = 1 AND name = 'foundation' AND checksum = $1`, migrations[0].Checksum).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("recorded foundation migration count = %d, want 1", count)
	}
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_schema_migrations
WHERE version = 2 AND name = 'lease_takeover' AND checksum = $1`, migrations[1].Checksum).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("recorded lease_takeover migration count = %d, want 1", count)
	}
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM apex_schema_migrations
WHERE version = 3 AND name = 'first_attempt_execution' AND checksum = $1`, migrations[2].Checksum).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("recorded first_attempt_execution migration count = %d, want 1", count)
	}
}

func TestPostgreSQLIntegrationT1FailClosedInconsistentState(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Omitted transaction metadata uses the deterministic command metadata ID.
	defaultReq := sampleCreation(t, uniqueIntegrationID("t1defaulttx"))
	defaultReq.TransactionID = ""
	first, err := CreateOperation(ctx, db, defaultReq)
	if err != nil || first.Outcome != Committed || first.Replayed {
		t.Fatalf("default transaction ID create: outcome=%s replayed=%v err=%v", first.Outcome, first.Replayed, err)
	}
	var storedTransactionID string
	if err := db.QueryRowContext(ctx, `
SELECT transaction_id FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2`, t1CommandScope, defaultReq.Identity.OperationID).Scan(&storedTransactionID); err != nil {
		t.Fatal(err)
	}
	if want := defaultReq.effectiveTransactionID(); storedTransactionID != want {
		t.Fatalf("stored transaction ID = %q, want %q", storedTransactionID, want)
	}
	replay, err := CreateOperation(ctx, db, defaultReq)
	if err != nil || replay.Outcome != Committed || !replay.Replayed || replay.Record != first.Record {
		t.Fatalf("default transaction ID replay: outcome=%s replayed=%v err=%v", replay.Outcome, replay.Replayed, err)
	}

	var originalSchemaVersion int64
	var originalHaltScope, originalHaltStatus sql.NullString
	if err := db.QueryRowContext(ctx, `
SELECT schema_version, halt_scope, halt_status
FROM apex_store_state WHERE singleton = TRUE`).Scan(&originalSchemaVersion, &originalHaltScope, &originalHaltStatus); err != nil {
		t.Fatal(err)
	}
	restoreStoreState := func() {
		if _, err := db.ExecContext(context.Background(), `
UPDATE apex_store_state
SET schema_version = $1, halt_scope = $2, halt_status = $3
WHERE singleton = TRUE`, originalSchemaVersion, originalHaltScope, originalHaltStatus); err != nil {
			t.Errorf("restore store state: %v", err)
		}
	}
	defer restoreStoreState()

	if _, err := db.ExecContext(ctx, `UPDATE apex_store_state SET schema_version = 999 WHERE singleton = TRUE`); err != nil {
		t.Fatal(err)
	}
	unsupportedReq := sampleCreation(t, uniqueIntegrationID("t1schema"))
	if res, err := CreateOperation(ctx, db, unsupportedReq); res.Outcome != NotCommitted || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema create: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveCreateOperation(ctx, db, unsupportedReq); res.Outcome != CorruptInconsistent || !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema resolve: outcome=%s err=%v", res.Outcome, err)
	}
	restoreStoreState()

	if _, err := db.ExecContext(ctx, `
UPDATE apex_store_state SET halt_scope = 'store', halt_status = 'HALTED'
WHERE singleton = TRUE`); err != nil {
		t.Fatal(err)
	}
	haltedReq := sampleCreation(t, uniqueIntegrationID("t1halted"))
	if res, err := CreateOperation(ctx, db, haltedReq); res.Outcome != NotCommitted || !errors.Is(err, ErrStoreHalted) {
		t.Fatalf("halted store create: outcome=%s err=%v", res.Outcome, err)
	}
	if res, err := ResolveCreateOperation(ctx, db, defaultReq); res.Outcome != Committed || !res.Replayed || err != nil {
		t.Fatalf("committed resolution while halted: outcome=%s replayed=%v err=%v", res.Outcome, res.Replayed, err)
	}
	if res, err := ResolveCreateOperation(ctx, db, haltedReq); res.Outcome != NotCommitted || !errors.Is(err, ErrStoreHalted) {
		t.Fatalf("absent resolution while halted: outcome=%s err=%v", res.Outcome, err)
	}
	restoreStoreState()

	highBeforeCapacity, tipBeforeCapacity, _ := readGlobalState(t, db)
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
WHERE allocator_name = 'canonical_journal_sequence'`, fmt.Sprint(highBeforeCapacity+1)); err != nil {
		t.Fatal(err)
	}
	capacityReq := sampleCreation(t, uniqueIntegrationID("t1capacity"))
	if res, err := CreateOperation(ctx, db, capacityReq); res.Outcome != NotCommitted || !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("insufficient capacity create: outcome=%s err=%v", res.Outcome, err)
	}
	highAfterCapacity, tipAfterCapacity, _ := readGlobalState(t, db)
	if highAfterCapacity != highBeforeCapacity || tipAfterCapacity != tipBeforeCapacity {
		t.Fatal("insufficient sequence capacity changed global state")
	}
	restoreMaximum()

	var originalPayloadDigest string
	if err := db.QueryRowContext(ctx, `
SELECT payload_digest FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2`, t1CommandScope, defaultReq.Identity.OperationID).Scan(&originalPayloadDigest); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE apex_idempotency_outcomes SET payload_digest = $1
WHERE command_scope = $2 AND command_key = $3`,
		strings.Repeat("0", 64), t1CommandScope, defaultReq.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	resolveCorrupt, err := ResolveCreateOperation(ctx, db, defaultReq)
	if resolveCorrupt.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt idempotency resolve: outcome=%s err=%v", resolveCorrupt.Outcome, err)
	}
	createCorrupt, err := CreateOperation(ctx, db, defaultReq)
	if createCorrupt.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt idempotency create: outcome=%s err=%v", createCorrupt.Outcome, err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE apex_idempotency_outcomes SET payload_digest = $1
WHERE command_scope = $2 AND command_key = $3`,
		originalPayloadDigest, t1CommandScope, defaultReq.Identity.OperationID); err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(ctx, `
UPDATE apex_operations SET reconciliation_budget_current = 1
WHERE operation_id = $1`, defaultReq.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOperationCreation(ctx, db, defaultReq.Identity.OperationID); !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt authority verification err=%v, want ErrCorruptStore", err)
	}
	resolveAuthority, err := ResolveCreateOperation(ctx, db, defaultReq)
	if resolveAuthority.Outcome != CorruptInconsistent || !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("corrupt authority resolve: outcome=%s err=%v", resolveAuthority.Outcome, err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE apex_operations SET reconciliation_budget_current = 0
WHERE operation_id = $1`, defaultReq.Identity.OperationID); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOperationCreation(ctx, db, defaultReq.Identity.OperationID); err != nil {
		t.Fatalf("verify after restore: %v", err)
	}
}

func TestPostgreSQLIntegrationT1ReadBackDetectsCorruption(t *testing.T) {
	db := integrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req := sampleCreation(t, uniqueIntegrationID("t1corrupt"))
	res, err := CreateOperation(ctx, db, req)
	if err != nil || res.Outcome != Committed {
		t.Fatalf("create: outcome=%s err=%v", res.Outcome, err)
	}
	creation, err := VerifyOperationCreation(ctx, db, req.Identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	var originalHex, originalSHA string
	if err := db.QueryRowContext(ctx, `
SELECT payload_canonical_hex, payload_canonical_sha256
FROM apex_canonical_records
WHERE operation_id = $1 AND journal_sequence = $2::numeric`,
		req.Identity.OperationID, fmt.Sprint(creation.Prepared.JournalSequence),
	).Scan(&originalHex, &originalSHA); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = db.ExecContext(context.Background(), `
UPDATE apex_canonical_records
SET payload_canonical_hex = $1, payload_canonical_sha256 = $2
WHERE operation_id = $3 AND journal_sequence = $4::numeric`,
			originalHex, originalSHA, req.Identity.OperationID, fmt.Sprint(creation.Prepared.JournalSequence))
	}()

	if _, err := db.ExecContext(ctx, `
UPDATE apex_canonical_records
SET payload_canonical_hex = $1
WHERE operation_id = $2 AND journal_sequence = $3::numeric`,
		strings.Repeat("00", 16), req.Identity.OperationID, fmt.Sprint(creation.Prepared.JournalSequence),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOperationCreation(ctx, db, req.Identity.OperationID); err == nil {
		t.Fatal("corrupted canonical payload was accepted")
	}
}
