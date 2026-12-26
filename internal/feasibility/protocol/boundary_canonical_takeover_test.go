package protocol

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"
)

func assertCanonicalHistory(t *testing.T, journal *InMemoryJournal, operationID string) []Record {
	t.Helper()
	snapshot := journal.CloneSnapshot()
	history, err := journal.History(operationID)
	if err != nil {
		t.Fatal(err)
	}
	view, ok, err := journal.Lookup(operationID)
	if err != nil || !ok {
		t.Fatalf("lookup ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(history, view.History) {
		t.Fatalf("history mismatch: history=%+v view.History=%+v", history, view.History)
	}
	if len(history) == 0 || len(snapshot.History) != len(history) {
		t.Fatalf("snapshot history length=%d operation history length=%d", len(snapshot.History), len(history))
	}
	if view.Latest != history[len(history)-1] {
		t.Fatalf("latest=%+v want=%+v", view.Latest, history[len(history)-1])
	}
	if snapshot.HighestSequence != history[len(history)-1].JournalSequence {
		t.Fatalf("highest sequence=%d latest sequence=%d", snapshot.HighestSequence, history[len(history)-1].JournalSequence)
	}
	for i, record := range history {
		if record != snapshot.History[i] {
			t.Fatalf("snapshot history[%d]=%+v want=%+v", i, snapshot.History[i], record)
		}
		if record.JournalSequence != uint64(i+1) {
			t.Fatalf("history[%d] sequence=%d want=%d", i, record.JournalSequence, i+1)
		}
		if record.RecordDigest != record.Digest() {
			t.Fatalf("history[%d] digest=%s want=%s", i, record.RecordDigest, record.Digest())
		}
		if i == 0 {
			if record.PreviousDigest != "" {
				t.Fatalf("history[0] previous digest=%q want empty", record.PreviousDigest)
			}
		} else if record.PreviousDigest != history[i-1].RecordDigest {
			t.Fatalf("history[%d] previous digest=%s want=%s", i, record.PreviousDigest, history[i-1].RecordDigest)
		}
	}
	return history
}

func TestBoundaryTakeoverCanonicalPublicationAndDigestBindings(t *testing.T) {
	_, journal, _, _, identity := prepared(t)
	beforeView, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok {
		t.Fatalf("before lookup ok=%v err=%v", ok, err)
	}
	beforeSequence := journal.Sequence()
	lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
	if err != nil {
		t.Fatalf("takeover err=%v", err)
	}
	wantLease := Lease{RecoveryOwner: "recovery-2", RecoveryGeneration: 2}
	if lease != wantLease {
		t.Fatalf("lease=%+v want=%+v", lease, wantLease)
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok {
		t.Fatalf("after lookup ok=%v err=%v", ok, err)
	}
	wantIdentity := identity.Copy()
	wantIdentity.FencingGeneration = 8
	if view.Lease != wantLease || view.FencingGeneration != 8 || view.Identity != wantIdentity {
		t.Fatalf("ownership binding view=%+v", view)
	}
	if view.Latest.State != StateIntentDurable || view.Latest.JournalSequence != beforeSequence+1 {
		t.Fatalf("latest state/sequence=%+v", view.Latest)
	}

	history := assertCanonicalHistory(t, journal, identity.OperationID)
	if len(history) != len(beforeView.History)+1 {
		t.Fatalf("history length=%d want=%d", len(history), len(beforeView.History)+1)
	}
	record := history[len(history)-1]
	wantRecord := Record{
		Identity:                   wantIdentity,
		TransitionType:             TransitionLeaseTakeover,
		PriorState:                 StateIntentDurable,
		State:                      StateIntentDurable,
		ExecutionAttempt:           beforeView.Latest.ExecutionAttempt,
		ExecutionCount:             beforeView.Latest.ExecutionCount,
		RecoveryOwner:              "recovery-2",
		RecoveryGeneration:         2,
		FencingGeneration:          8,
		CounterGeneration:          beforeView.CounterGeneration,
		CounterRequestID:           beforeView.Latest.CounterRequestID,
		EvidenceID:                 beforeView.Latest.EvidenceID,
		EvidenceDigest:             beforeView.Latest.EvidenceDigest,
		EvidenceAssurance:          beforeView.Latest.EvidenceAssurance,
		ObservationType:            beforeView.Latest.ObservationType,
		Evidence:                   beforeView.Latest.Evidence,
		ExecutionAuthorizationID:   beforeView.Latest.ExecutionAuthorizationID,
		RetryAuthorizationID:       beforeView.Latest.RetryAuthorizationID,
		TakeoverID:                 "takeover-op-1-3",
		PreviousOwner:              "recovery-1",
		PreviousRecoveryGeneration: 1,
		PreviousFencingGeneration:  7,
		JournalSequence:            beforeSequence + 1,
		PreviousDigest:             beforeView.Latest.RecordDigest,
	}
	wantRecord.RecordDigest = wantRecord.Digest()
	if record != wantRecord {
		t.Fatalf("canonical takeover record=%+v want=%+v", record, wantRecord)
	}
	if record.RecordDigest == "" || record.RecordDigest == beforeView.Latest.RecordDigest || record.RecordDigest != record.Digest() {
		t.Fatalf("canonical digest mismatch: %q", record.RecordDigest)
	}

	snapshot := journal.CloneSnapshot()
	if len(snapshot.Takeovers) != 1 {
		t.Fatalf("takeovers=%d want 1", len(snapshot.Takeovers))
	}
	wantEvent := LeaseTakeoverEvent{
		TakeoverID:                 "takeover-op-1-3",
		AttemptID:                  identity.AttemptID,
		ProtocolEpochText:          fmt.Sprint(uint64(identity.ProtocolEpoch)),
		OperationID:                identity.OperationID,
		PreviousOwner:              "recovery-1",
		NewOwner:                   "recovery-2",
		TakeoverReason:             "coordinator-takeover",
		PreviousRecoveryGeneration: 1,
		NewRecoveryGeneration:      2,
		PreviousFencingGeneration:  7,
		NewFencingGeneration:       8,
		JournalSequence:            beforeSequence + 1,
		PreviousDigest:             beforeView.Latest.RecordDigest,
		EventDigest:                record.RecordDigest,
	}
	if snapshot.Takeovers[0] != wantEvent {
		t.Fatalf("takeover event=%+v want=%+v", snapshot.Takeovers[0], wantEvent)
	}

	// Returned views and snapshots are isolated clones.
	view.Lease.RecoveryOwner = "mutated"
	snapshot.History[0].EvidenceDigest = "mutated"
	snapshot.Takeovers[0].NewOwner = "mutated"
	reloaded, _, _ := journal.Lookup(identity.OperationID)
	resnapshot := journal.CloneSnapshot()
	if reloaded.Lease.RecoveryOwner != "recovery-2" || resnapshot.History[0].EvidenceDigest == "mutated" || resnapshot.Takeovers[0].NewOwner != "recovery-2" {
		t.Fatalf("clone isolation failed: view=%+v snapshot=%+v", reloaded, resnapshot)
	}
	assertCanonicalHistory(t, journal, identity.OperationID)

	// Every takeover canonical binding participates in the record digest.
	mutations := []struct {
		name string
		fn   func(*Record)
	}{
		{"takeover-id", func(r *Record) { r.TakeoverID += "-forged" }},
		{"previous-owner", func(r *Record) { r.PreviousOwner = "recovery-forged" }},
		{"previous-recovery-generation", func(r *Record) { r.PreviousRecoveryGeneration++ }},
		{"previous-fencing-generation", func(r *Record) { r.PreviousFencingGeneration++ }},
		{"new-owner", func(r *Record) { r.RecoveryOwner = "recovery-forged" }},
		{"new-recovery-generation", func(r *Record) { r.RecoveryGeneration++ }},
		{"new-fencing-generation", func(r *Record) { r.FencingGeneration++ }},
		{"identity-fencing-generation", func(r *Record) { r.Identity.FencingGeneration++ }},
		{"identity-attempt", func(r *Record) { r.Identity.AttemptID += "-forged" }},
		{"identity-operation", func(r *Record) { r.Identity.OperationID += "-forged" }},
		{"identity-epoch", func(r *Record) { r.Identity.ProtocolEpoch++ }},
		{"identity-external-effect", func(r *Record) { r.Identity.ExternalEffectID += "-forged" }},
		{"identity-fingerprint", func(r *Record) { r.Identity.EffectFingerprint += "-forged" }},
		{"identity-intent", func(r *Record) { r.Identity.IntentDigest += "-forged" }},
		{"prior-state", func(r *Record) { r.PriorState = StatePrepared }},
		{"state", func(r *Record) { r.State = StatePrepared }},
		{"evidence-digest", func(r *Record) { r.EvidenceDigest = "forged" }},
		{"journal-sequence", func(r *Record) { r.JournalSequence++ }},
		{"previous-digest", func(r *Record) { r.PreviousDigest = "forged" }},
	}
	for _, mutation := range mutations {
		t.Run(mutation.name, func(t *testing.T) {
			changed := record
			mutation.fn(&changed)
			if changed.Digest() == record.Digest() {
				t.Fatal("mutated takeover field not bound into canonical digest")
			}
			if EquivalentTransition(changed, record) {
				t.Fatal("mutated takeover field considered equivalent")
			}
		})
	}
	if EquivalentTransition(record, record.CopyForJournal()) != true {
		t.Fatal("exact takeover record not equivalent to copy")
	}
}

func TestBoundaryTakeoverRejectsStaleAndConflictWithoutMutation(t *testing.T) {
	cases := []struct {
		name      string
		operation string
		owner     string
		gen       uint64
		fencing   uint64
		newOwner  string
		want      error
	}{
		{"missing operation", "op-missing", "recovery-1", 1, 7, "recovery-2", ErrOperationNotFound},
		{"empty previous owner", "op-1", "", 1, 7, "recovery-2", ErrStaleOwner},
		{"wrong previous owner", "op-1", "recovery-other", 1, 7, "recovery-2", ErrStaleOwner},
		{"zero previous recovery generation", "op-1", "recovery-1", 0, 7, "recovery-2", ErrStaleOwner},
		{"wrong previous recovery generation", "op-1", "recovery-1", 2, 7, "recovery-2", ErrStaleOwner},
		{"zero previous fencing generation", "op-1", "recovery-1", 1, 0, "recovery-2", ErrStaleFencing},
		{"wrong previous fencing generation", "op-1", "recovery-1", 1, 6, "recovery-2", ErrStaleFencing},
		{"empty new owner", "op-1", "recovery-1", 1, 7, "", ErrLeaseConflict},
		{"same new owner", "op-1", "recovery-1", 1, 7, "recovery-1", ErrLeaseConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, journal, _, _, identity := prepared(t)
			beforeSnapshot := journal.CloneSnapshot()
			beforeView, ok, err := journal.Lookup(identity.OperationID)
			if err != nil || !ok {
				t.Fatalf("lookup ok=%v err=%v", ok, err)
			}
			lease, err := journal.Takeover(tc.operation, tc.owner, tc.gen, tc.fencing, tc.newOwner)
			if !errors.Is(err, tc.want) {
				t.Fatalf("takeover err=%v want=%v", err, tc.want)
			}
			if lease != (Lease{}) {
				t.Fatalf("failed takeover returned lease=%+v", lease)
			}
			afterSnapshot := journal.CloneSnapshot()
			afterView, _, _ := journal.Lookup(identity.OperationID)
			if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeView, afterView) {
				t.Fatalf("failed takeover mutated journal: before snapshot=%+v view=%+v after snapshot=%+v view=%+v", beforeSnapshot, beforeView, afterSnapshot, afterView)
			}
			assertCanonicalHistory(t, journal, identity.OperationID)
		})
	}

	t.Run("duplicate and conflicting takeover after winner", func(t *testing.T) {
		_, journal, _, _, identity := prepared(t)
		if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
			t.Fatal(err)
		}
		beforeSnapshot := journal.CloneSnapshot()
		beforeView, _, _ := journal.Lookup(identity.OperationID)
		attempts := []struct {
			name     string
			owner    string
			gen      uint64
			fencing  uint64
			newOwner string
			want     error
		}{
			{"exact duplicate predecessor takeover", "recovery-1", 1, 7, "recovery-2", ErrStaleOwner},
			{"conflicting owner uses current state with same new owner", "recovery-2", 2, 8, "recovery-2", ErrLeaseConflict},
			{"stale fencing with current owner", "recovery-2", 2, 7, "recovery-3", ErrStaleFencing},
			{"stale owner with current fencing", "recovery-1", 1, 8, "recovery-3", ErrStaleOwner},
		}
		for _, attempt := range attempts {
			lease, err := journal.Takeover(identity.OperationID, attempt.owner, attempt.gen, attempt.fencing, attempt.newOwner)
			if !errors.Is(err, attempt.want) || lease != (Lease{}) {
				t.Fatalf("%s lease=%+v err=%v want=%v", attempt.name, lease, err, attempt.want)
			}
			afterSnapshot := journal.CloneSnapshot()
			afterView, _, _ := journal.Lookup(identity.OperationID)
			if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeView, afterView) {
				t.Fatalf("%s mutated journal", attempt.name)
			}
		}
		assertCanonicalHistory(t, journal, identity.OperationID)
	})
}

func TestBoundaryTakeoverOverflowAndPublicationFailureLeaveOwnershipUnchanged(t *testing.T) {
	t.Run("recovery generation overflow", func(t *testing.T) {
		_, journal, _, _, identity := prepared(t)
		journal.opMu.Lock()
		journal.mu.Lock()
		view := journal.operations[identity.OperationID]
		view.Lease.RecoveryGeneration = math.MaxUint64
		journal.mu.Unlock()
		journal.opMu.Unlock()
		beforeSnapshot := journal.CloneSnapshot()
		beforeView, _, _ := journal.Lookup(identity.OperationID)
		lease, err := journal.Takeover(identity.OperationID, "recovery-1", math.MaxUint64, 7, "recovery-2")
		if !errors.Is(err, ErrSequenceExhausted) || lease != (Lease{}) {
			t.Fatalf("overflow lease=%+v err=%v", lease, err)
		}
		afterSnapshot := journal.CloneSnapshot()
		afterView, _, _ := journal.Lookup(identity.OperationID)
		if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeView, afterView) {
			t.Fatalf("recovery generation overflow mutated journal")
		}
	})

	t.Run("fencing generation overflow", func(t *testing.T) {
		_, journal, _, _, identity := prepared(t)
		journal.opMu.Lock()
		journal.mu.Lock()
		view := journal.operations[identity.OperationID]
		view.FencingGeneration = math.MaxUint64
		journal.mu.Unlock()
		journal.opMu.Unlock()
		beforeSnapshot := journal.CloneSnapshot()
		beforeView, _, _ := journal.Lookup(identity.OperationID)
		lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, math.MaxUint64, "recovery-2")
		if !errors.Is(err, ErrSequenceExhausted) || lease != (Lease{}) {
			t.Fatalf("overflow lease=%+v err=%v", lease, err)
		}
		afterSnapshot := journal.CloneSnapshot()
		afterView, _, _ := journal.Lookup(identity.OperationID)
		if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeView, afterView) {
			t.Fatalf("fencing generation overflow mutated journal")
		}
	})

	t.Run("canonical publication sequence overflow", func(t *testing.T) {
		_, journal, _, _, identity := prepared(t)
		journal.opMu.Lock()
		journal.mu.Lock()
		journal.highest = math.MaxUint64
		journal.mu.Unlock()
		journal.opMu.Unlock()
		beforeSnapshot := journal.CloneSnapshot()
		beforeView, _, _ := journal.Lookup(identity.OperationID)
		lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
		if !errors.Is(err, ErrSequenceExhausted) || lease != (Lease{}) {
			t.Fatalf("publication overflow lease=%+v err=%v", lease, err)
		}
		afterSnapshot := journal.CloneSnapshot()
		afterView, _, _ := journal.Lookup(identity.OperationID)
		if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeView, afterView) {
			t.Fatalf("publication overflow mutated journal: before view=%+v after view=%+v", beforeView, afterView)
		}
		if afterView.Lease.RecoveryOwner != "recovery-1" || afterView.Lease.RecoveryGeneration != 1 || afterView.FencingGeneration != 7 || afterView.Identity.FencingGeneration != 7 {
			t.Fatalf("failed publication changed ownership: %+v", afterView)
		}
	})
}

func TestBoundaryTakeoverConcurrentOneWinnerCanonical(t *testing.T) {
	_, journal, _, _, identity := prepared(t)
	start := make(chan struct{})
	type result struct {
		owner string
		lease Lease
		err   error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, owner := range []string{"recovery-2", "recovery-3"} {
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			<-start
			lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, owner)
			results <- result{owner: owner, lease: lease, err: err}
		}(owner)
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	losers := 0
	winnerOwner := ""
	for result := range results {
		switch {
		case result.err == nil:
			winners++
			winnerOwner = result.owner
			if result.lease != (Lease{RecoveryOwner: result.owner, RecoveryGeneration: 2}) {
				t.Fatalf("winner lease=%+v owner=%s", result.lease, result.owner)
			}
		case errors.Is(result.err, ErrStaleOwner):
			losers++
			if result.lease != (Lease{}) {
				t.Fatalf("loser returned lease=%+v", result.lease)
			}
		default:
			t.Fatalf("unexpected takeover error owner=%s err=%v", result.owner, result.err)
		}
	}
	if winners != 1 || losers != 1 {
		t.Fatalf("winners=%d losers=%d want 1/1", winners, losers)
	}
	snapshot := journal.CloneSnapshot()
	if len(snapshot.Takeovers) != 1 || snapshot.Takeovers[0].NewOwner != winnerOwner {
		t.Fatalf("takeover events=%+v winner=%s", snapshot.Takeovers, winnerOwner)
	}
	history := assertCanonicalHistory(t, journal, identity.OperationID)
	if len(history) != 3 {
		t.Fatalf("history length=%d want 3", len(history))
	}
	view, _, _ := journal.Lookup(identity.OperationID)
	if view.Lease.RecoveryOwner != winnerOwner || view.Lease.RecoveryGeneration != 2 || view.FencingGeneration != 8 {
		t.Fatalf("final view=%+v", view)
	}
}

func TestBoundaryTakeoverStaleExecutionRejectedWithoutLedgerMutation(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	beforeSnapshot := journal.CloneSnapshot()
	beforeHistory := assertCanonicalHistory(t, journal, identity.OperationID)
	beforeView, _, _ := journal.Lookup(identity.OperationID)
	if _, err := c.Execute(identity); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("stale execute err=%v want ErrStaleOwner", err)
	}
	if _, err := c.Recover(identity); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("stale recover err=%v want ErrStaleOwner", err)
	}
	if _, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1)); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("stale retry authorization err=%v want ErrStaleOwner", err)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("stale execution invoked effect %d times", effect.InvocationCount())
	}
	afterSnapshot := journal.CloneSnapshot()
	afterHistory := assertCanonicalHistory(t, journal, identity.OperationID)
	afterView, _, _ := journal.Lookup(identity.OperationID)
	if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeHistory, afterHistory) || !reflect.DeepEqual(beforeView, afterView) {
		t.Fatalf("stale execution mutated journal: before snapshot=%+v view=%+v after snapshot=%+v view=%+v", beforeSnapshot, beforeView, afterSnapshot, afterView)
	}
	if len(afterSnapshot.EffectLedger) != 0 || len(afterSnapshot.ExecutionAuthorizations) != 0 || len(afterSnapshot.RetryAuthorizations) != 0 {
		t.Fatalf("stale execution created ledger/auth state: %+v", afterSnapshot)
	}
}

func TestBoundaryTakeoverCallbackSerializedAgainstInvocation(t *testing.T) {
	// Timeout is a deadlock guard only; ordering is established by channels.
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	invocationEntered := make(chan struct{})
	releaseInvocation := make(chan struct{})
	var once sync.Once
	journal.setBeforeExecutionInvocationHook(func() {
		once.Do(func() { close(invocationEntered) })
		<-releaseInvocation
	})
	executionDone := make(chan boundaryExecutionResult, 1)
	go func() {
		record, err := c.Execute(identity)
		executionDone <- boundaryExecutionResult{record: record, err: err}
	}()
	select {
	case <-invocationEntered:
	case <-time.After(boundaryTimeout):
		t.Fatal("execution did not reach invocation barrier")
	}
	before := journal.CloneSnapshot()
	beforeView, _, _ := journal.Lookup(identity.OperationID)
	takeoverEntered := make(chan struct{})
	releaseTakeoverAdmission := make(chan struct{})
	var takeoverOnce sync.Once
	journal.setBeforeTakeoverAdmissionHook(func() {
		takeoverOnce.Do(func() { close(takeoverEntered) })
		<-releaseTakeoverAdmission
	})
	takeoverDone := make(chan boundaryTakeoverResult, 1)
	go func() {
		lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
		takeoverDone <- boundaryTakeoverResult{lease: lease, err: err}
	}()
	select {
	case <-takeoverEntered:
	case <-time.After(boundaryTimeout):
		t.Fatal("takeover did not reach admission barrier")
	}
	// The journal lock is still held by the paused execution transaction.
	if journal.opMu.TryLock() {
		journal.opMu.Unlock()
		t.Fatal("execution released opMu across invocation callback")
	}
	if !reflect.DeepEqual(before, journal.CloneSnapshot()) {
		t.Fatal("takeover mutated journal while execution owned invocation boundary")
	}
	close(releaseTakeoverAdmission)
	close(releaseInvocation)
	select {
	case result := <-executionDone:
		if result.err != nil || result.record.State != StateCompletionDurable {
			t.Fatalf("execution result=%+v err=%v", result.record, result.err)
		}
	case <-time.After(boundaryTimeout):
		t.Fatal("execution did not complete")
	}
	select {
	case result := <-takeoverDone:
		if !errors.Is(result.err, ErrQuarantined) || result.lease != (Lease{}) {
			t.Fatalf("takeover result=%+v err=%v want ErrQuarantined", result.lease, result.err)
		}
	case <-time.After(boundaryTimeout):
		t.Fatal("takeover did not complete")
	}
	after := journal.CloneSnapshot()
	if len(after.Takeovers) != 0 {
		t.Fatalf("terminal takeover published event: %+v", after.Takeovers)
	}
	if len(after.History) != len(before.History)+2 {
		t.Fatalf("history length=%d want=%d", len(after.History), len(before.History)+2)
	}
	afterView, _, _ := journal.Lookup(identity.OperationID)
	if afterView.Lease != beforeView.Lease || afterView.FencingGeneration != beforeView.FencingGeneration || afterView.Identity.FencingGeneration != beforeView.FencingGeneration {
		t.Fatalf("failed takeover changed ownership: before=%+v after=%+v", beforeView, afterView)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("invocation count=%d want 1", effect.InvocationCount())
	}
	assertCanonicalHistory(t, journal, identity.OperationID)
}
