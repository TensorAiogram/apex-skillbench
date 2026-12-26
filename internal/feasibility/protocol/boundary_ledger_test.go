package protocol

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func recordEffectEntryForTest(j *InMemoryJournal, entry EffectLedgerEntry) error {
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.recordEffectEntryLocked(entry)
}

func completedLedgerSetup(t *testing.T) (*RecoveryCoordinator, *InMemoryJournal, *FakeMonotonicCounter, *FakeEffectExecutor, OperationIdentity, EffectLedgerEntry) {
	t.Helper()
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	completed, err := c.Execute(identity)
	if err != nil || completed.State != StateCompletionDurable {
		t.Fatalf("completed setup record=%+v err=%v", completed, err)
	}
	entry, ok := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if !ok {
		t.Fatal("completed setup missing ledger entry")
	}
	return c, journal, counter, effect, identity, entry
}

func pendingLedgerSetup(t *testing.T) (*RecoveryCoordinator, *InMemoryJournal, *FakeMonotonicCounter, *FakeEffectExecutor, OperationIdentity, EffectLedgerEntry) {
	t.Helper()
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterExecutionAdmission)
	record, err := c.Execute(identity)
	if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectStarted {
		t.Fatalf("pending setup record=%+v err=%v", record, err)
	}
	entry, ok := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if !ok {
		t.Fatal("pending setup missing ledger entry")
	}
	if entry.Status != EffectPending || entry.InvocationStarted || entry.ExecutionCount != 0 {
		t.Fatalf("pending setup entry=%+v", entry)
	}
	return c, journal, counter, effect, identity, entry
}

func assertLedgerMutationRejected(t *testing.T, journal *InMemoryJournal, effect *FakeEffectExecutor, entry EffectLedgerEntry, want error) {
	t.Helper()
	beforeSnapshot := journal.CloneSnapshot()
	beforeHistory, historyErr := journal.History(entry.Identity.OperationID)
	beforeView, viewOK, viewErr := journal.Lookup(entry.Identity.OperationID)
	if historyErr != nil && !errors.Is(historyErr, ErrOperationNotFound) {
		t.Fatal(historyErr)
	}
	if viewErr != nil {
		t.Fatalf("lookup before err=%v", viewErr)
	}
	beforeInvocations := effect.InvocationCount()
	got := recordEffectEntryForTest(journal, entry)
	if !errors.Is(got, want) {
		t.Fatalf("ledger mutation error=%v want=%v entry=%+v", got, want, entry)
	}
	afterSnapshot := journal.CloneSnapshot()
	if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) {
		t.Fatalf("rejected ledger mutation changed journal snapshot:\nbefore=%+v\nafter=%+v", beforeSnapshot, afterSnapshot)
	}
	if viewOK {
		afterHistory, err := journal.History(entry.Identity.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		afterView, ok, err := journal.Lookup(entry.Identity.OperationID)
		if err != nil || !ok {
			t.Fatalf("lookup after err=%v ok=%v", err, ok)
		}
		if !reflect.DeepEqual(beforeHistory, afterHistory) {
			t.Fatalf("rejected ledger mutation changed history:\nbefore=%+v\nafter=%+v", beforeHistory, afterHistory)
		}
		if !reflect.DeepEqual(beforeView, afterView) {
			t.Fatalf("rejected ledger mutation changed view:\nbefore=%+v\nafter=%+v", beforeView, afterView)
		}
	}
	if effect.InvocationCount() != beforeInvocations {
		t.Fatalf("rejected ledger mutation changed executor invocations: %d -> %d", beforeInvocations, effect.InvocationCount())
	}
}

func TestBoundaryEffectLedgerRejectsFabricatedAndMutatedEntries(t *testing.T) {
	_, journal, _, effect, _, completed := completedLedgerSetup(t)
	_, pendingJournal, _, pendingEffect, pendingIdentity, pending := pendingLedgerSetup(t)

	t.Run("fabricated authorization", func(t *testing.T) {
		entry := completed
		entry.AuthorizationID = "exec-auth-fabricated"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrExecutionAuthorizationInvalid)
	})
	t.Run("fabricated ledger entry without operation", func(t *testing.T) {
		entry := completed
		entry.Identity.OperationID = "op-fabricated"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrIdentityConflict)
	})
	t.Run("changed attempt identity", func(t *testing.T) {
		entry := completed
		entry.Identity.AttemptID = "attempt-other"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrIdentityConflict)
	})
	t.Run("changed protocol epoch", func(t *testing.T) {
		entry := completed
		entry.Identity.ProtocolEpoch++
		assertLedgerMutationRejected(t, journal, effect, entry, ErrIdentityConflict)
	})
	t.Run("changed external effect identity", func(t *testing.T) {
		entry := completed
		entry.Identity.ExternalEffectID = "effect-other"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrIdentityConflict)
	})
	t.Run("changed effect fingerprint", func(t *testing.T) {
		entry := completed
		entry.Identity.EffectFingerprint = "fingerprint-other"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrEffectFingerprintConflict)
	})
	t.Run("changed fencing identity", func(t *testing.T) {
		entry := completed
		entry.Identity.FencingGeneration = 9
		assertLedgerMutationRejected(t, journal, effect, entry, ErrStaleFencing)
	})
	t.Run("arbitrary higher execution attempt", func(t *testing.T) {
		entry := completed
		entry.AuthorizedAttempt = 9
		entry.ActualAttempt = 9
		assertLedgerMutationRejected(t, journal, effect, entry, ErrExecutionAuthorizationInvalid)
	})
	t.Run("decreased cumulative execution count", func(t *testing.T) {
		entry := completed
		entry.ExecutionCount = 0
		assertLedgerMutationRejected(t, journal, effect, entry, ErrExternalEffectConflict)
	})
	t.Run("conflicting duplicate", func(t *testing.T) {
		entry := completed
		entry.Evidence.Result = "conflicting-result"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrExternalEffectConflict)
	})
	t.Run("changed authorization record digest", func(t *testing.T) {
		entry := completed
		entry.AuthorizationRecord = "forged-record-digest"
		assertLedgerMutationRejected(t, journal, effect, entry, ErrExecutionAuthorizationInvalid)
	})
	t.Run("unauthorized pending state", func(t *testing.T) {
		entry := pending
		entry.Status = EffectAmbiguous
		assertLedgerMutationRejected(t, pendingJournal, pendingEffect, entry, ErrExternalEffectConflict)
	})
	t.Run("invented invocation on pending", func(t *testing.T) {
		entry := pending
		entry.ActualAttempt = 1
		entry.ExecutionCount = 1
		assertLedgerMutationRejected(t, pendingJournal, pendingEffect, entry, ErrExternalEffectConflict)
	})
	t.Run("invented success while unconsumed", func(t *testing.T) {
		entry := pending
		entry.Status = EffectSucceeded
		assertLedgerMutationRejected(t, pendingJournal, pendingEffect, entry, ErrExternalEffectConflict)
	})
	t.Run("invented observed evidence", func(t *testing.T) {
		entry := pending
		entry.Status = EffectSucceeded
		entry.InvocationStarted = true
		entry.ActualAttempt = 1
		entry.ExecutionCount = 1
		entry.EffectObserved = true
		entry.Evidence = modelEvidence(pendingIdentity, 1, "invented-present", "invented-present", ObservationEffectPresent, "present")
		assertLedgerMutationRejected(t, pendingJournal, pendingEffect, entry, ErrExecutionAuthorizationInvalid)
	})
	t.Run("invented completion", func(t *testing.T) {
		entry := pending
		entry.Committed = true
		assertLedgerMutationRejected(t, pendingJournal, pendingEffect, entry, ErrExternalEffectConflict)
	})
	t.Run("invented completion evidence on completed attempt", func(t *testing.T) {
		entry := completed
		entry.ExecutionCount = 10
		assertLedgerMutationRejected(t, journal, effect, entry, ErrExternalEffectConflict)
	})

}

func TestBoundaryEffectLedgerExactDuplicateAcceptedWithoutMutation(t *testing.T) {
	_, journal, _, effect, _, completed := completedLedgerSetup(t)
	before := journal.CloneSnapshot()
	beforeHistory, err := journal.History(completed.Identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	invocations := effect.InvocationCount()
	if err := recordEffectEntryForTest(journal, completed); err != nil {
		t.Fatalf("exact duplicate ledger entry rejected: %v", err)
	}
	after := journal.CloneSnapshot()
	afterHistory, err := journal.History(completed.Identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.EffectLedger, after.EffectLedger) || !reflect.DeepEqual(beforeHistory, afterHistory) || effect.InvocationCount() != invocations {
		t.Fatalf("exact duplicate mutated journal or executor")
	}
	if _, err := journal.AppendTransition(beforeHistory[len(beforeHistory)-1]); !errors.Is(err, ErrDuplicateRecord) {
		t.Fatalf("journal history no longer duplicate-safe: %v", err)
	}
}

func TestBoundaryEffectLedgerCannotPromoteUnknownToAbsent(t *testing.T) {
	journal, _, _, identity := captureUnconsumedAuthorization(t)
	entry, ok := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if !ok {
		t.Fatal("capture setup missing ledger entry")
	}
	if entry.Status != EffectUnknown || entry.InvocationStarted {
		t.Fatalf("capture ledger setup=%+v want unknown unconsumed", entry)
	}
	absent := entry
	absent.Status = EffectAbsent
	assertLedgerMutationRejected(t, journal, &FakeEffectExecutor{}, absent, ErrExternalEffectConflict)
}

func TestBoundaryEffectLedgerMissingEffectRemainsUnknown(t *testing.T) {
	effect := NewFakeEffectExecutor()
	identity := testIdentity()
	status, err := effect.Observe(EffectObservation{
		AttemptID:         identity.AttemptID,
		ProtocolEpoch:     identity.ProtocolEpoch,
		OperationID:       identity.OperationID,
		ExternalEffectID:  identity.ExternalEffectID,
		EffectFingerprint: identity.EffectFingerprint,
		ExecutionAttempt:  1,
	})
	if err != nil || status != EffectUnknown {
		t.Fatalf("missing effect status=%s err=%v want EffectUnknown", status, err)
	}
	if effect.InvocationCount() != 0 || effect.ExecutionCount(identity.ExternalEffectID) != 0 {
		t.Fatalf("missing effect mutated executor counts: invocations=%d effect=%d", effect.InvocationCount(), effect.ExecutionCount(identity.ExternalEffectID))
	}
}

func TestBoundaryRetryPendingLedgerPreservesCumulativeCount(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceededAckLost)
	first, err := c.Execute(identity)
	if !errors.Is(err, ErrEffectAmbiguous) || first.State != StateReconciliationRequired {
		t.Fatalf("first attempt=%+v err=%v", first, err)
	}
	beforeRetry := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if beforeRetry.ExecutionCount != 1 || beforeRetry.AuthorizedAttempt != 1 || beforeRetry.ActualAttempt != 1 || !beforeRetry.InvocationStarted {
		t.Fatalf("attempt-1 ledger=%+v", beforeRetry)
	}
	if _, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1)); err != nil {
		t.Fatal(err)
	}
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterExecutionAdmission)
	second, err := c.Execute(identity)
	if !errors.Is(err, ErrJournalCorrupt) || second.State != StateEffectStarted || second.ExecutionAttempt != 2 {
		t.Fatalf("attempt-2 pending record=%+v err=%v", second, err)
	}
	ledger := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if ledger.AuthorizedAttempt != 2 || ledger.ActualAttempt != 0 || ledger.InvocationStarted || ledger.Status != EffectPending {
		t.Fatalf("attempt-2 pending ledger=%+v", ledger)
	}
	if ledger.ExecutionCount != beforeRetry.ExecutionCount || ledger.ExecutionCount != 1 {
		t.Fatalf("pending retry overwrote cumulative count: before=%d after=%d", beforeRetry.ExecutionCount, ledger.ExecutionCount)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("failed retry admission invoked effect: %d", effect.InvocationCount())
	}
}

func TestBoundaryStaleOwnerCannotMutateEffectLedger(t *testing.T) {
	c, journal, _, effect, identity := ambiguousExecutionSetup(t)
	beforeHistory, err := journal.History(identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	before := journal.CloneSnapshot()
	invocations := effect.InvocationCount()
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	afterTakeover := journal.CloneSnapshot()
	afterTakeoverHistory, _ := journal.History(identity.OperationID)
	if _, err := c.Execute(identity); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("stale execute err=%v", err)
	}
	if _, err := c.Recover(identity); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("stale recover err=%v", err)
	}
	afterHistory, _ := journal.History(identity.OperationID)
	after := journal.CloneSnapshot()
	if !reflect.DeepEqual(afterTakeover.EffectLedger, after.EffectLedger) {
		t.Fatalf("stale owner mutated ledger: before=%+v after=%+v", afterTakeover.EffectLedger, after.EffectLedger)
	}
	if !reflect.DeepEqual(afterTakeoverHistory, afterHistory) || len(afterHistory) != len(beforeHistory)+1 {
		t.Fatalf("stale owner mutated history: before=%d afterTakeover=%d after=%d", len(beforeHistory), len(afterTakeoverHistory), len(afterHistory))
	}
	if afterHistory[len(afterHistory)-1].TransitionType != TransitionLeaseTakeover {
		t.Fatalf("unexpected history tail: %+v", afterHistory[len(afterHistory)-1])
	}
	if effect.InvocationCount() != invocations {
		t.Fatalf("stale owner invoked effect: %d -> %d", invocations, effect.InvocationCount())
	}
	if len(before.EffectLedger) == 0 {
		t.Fatal("ambiguous setup produced no ledger entry")
	}
}

func TestBoundaryConcurrentLedgerPublication(t *testing.T) {
	_, journal, _, effect, _, completed := completedLedgerSetup(t)
	before := journal.CloneSnapshot()
	beforeHistory, _ := journal.History(completed.Identity.OperationID)
	invocations := effect.InvocationCount()

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs <- recordEffectEntryForTest(journal, completed)
		}()
		go func() {
			defer wg.Done()
			<-start
			conflict := completed
			conflict.ExecutionCount = 99
			errs <- recordEffectEntryForTest(journal, conflict)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	exactAccepted := 0
	conflictsRejected := 0
	for err := range errs {
		switch {
		case err == nil:
			exactAccepted++
		case errors.Is(err, ErrExternalEffectConflict):
			conflictsRejected++
		default:
			t.Fatalf("unexpected concurrent ledger error: %v", err)
		}
	}
	if exactAccepted != 16 || conflictsRejected != 16 {
		t.Fatalf("concurrent publication accepted=%d rejected=%d", exactAccepted, conflictsRejected)
	}
	after := journal.CloneSnapshot()
	afterHistory, _ := journal.History(completed.Identity.OperationID)
	if !reflect.DeepEqual(before.EffectLedger, after.EffectLedger) || !reflect.DeepEqual(beforeHistory, afterHistory) || effect.InvocationCount() != invocations {
		t.Fatalf("concurrent publication changed durable state or executor count")
	}
}

func TestBoundaryStaleOwnerDirectLedgerUpdateRejectedAfterTakeover(t *testing.T) {
	_, journal, _, effect, identity, pending := pendingLedgerSetup(t)
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	updated := pending
	updated.InvocationStarted = true
	updated.ActualAttempt = 1
	updated.ExecutionCount = 1
	updated.Status = EffectSucceeded
	assertLedgerMutationRejected(t, journal, effect, updated, ErrStaleOwner)

	completed := pending
	completed.Status = EffectUnknown
	completed.ExecutionCount = 0
	assertLedgerMutationRejected(t, journal, effect, completed, ErrStaleOwner)
}

func TestBoundaryNewOwnerRecoverySynchronizesExistingLedgerFromCanonicalHistory(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterEffectInvocation)
	record, err := c.Execute(identity)
	if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectStarted {
		t.Fatalf("failure setup record=%+v err=%v", record, err)
	}
	beforeLedger := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if beforeLedger.Status != EffectSucceeded || !beforeLedger.InvocationStarted || beforeLedger.ActualAttempt != 1 || beforeLedger.ExecutionCount != 1 || beforeLedger.EffectObserved || beforeLedger.Committed {
		t.Fatalf("failure-after-invocation ledger=%+v", beforeLedger)
	}
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	identity8 := identity
	identity8.FencingGeneration = 8
	newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: counter, Effect: effect}
	recovered, err := newOwner.Recover(identity8)
	if err != nil || recovered.State != StateCompletionDurable || recovered.RecoveryOwner != "recovery-2" || recovered.RecoveryGeneration != 2 || recovered.FencingGeneration != 8 {
		t.Fatalf("new owner recovery record=%+v err=%v", recovered, err)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("recovery re-invoked effect: %d", effect.InvocationCount())
	}
	snapshot := journal.CloneSnapshot()
	ledger := snapshot.EffectLedger[identity.ExternalEffectID]
	if ledger.Status != EffectSucceeded || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed || ledger.AuthorizedAttempt != 1 || ledger.ActualAttempt != 1 || ledger.ExecutionCount != 1 || ledger.AuthorizationID != beforeLedger.AuthorizationID || ledger.AuthorizationRecord != beforeLedger.AuthorizationRecord || ledger.Identity != beforeLedger.Identity {
		t.Fatalf("recovered ledger=%+v before=%+v", ledger, beforeLedger)
	}
	history := assertCanonicalHistory(t, journal, identity.OperationID)
	if len(history) != len(journal.CloneSnapshot().History) {
		t.Fatalf("history mismatch")
	}
	if len(history) < 2 || history[len(history)-2].State != StateEffectObserved || history[len(history)-1].State != StateCompletionDurable {
		t.Fatalf("recovery history tail=%+v", history)
	}
	for _, r := range history[len(history)-2:] {
		if r.RecoveryOwner != "recovery-2" || r.RecoveryGeneration != 2 || r.FencingGeneration != 8 || r.ExecutionAuthorizationID != beforeLedger.AuthorizationID {
			t.Fatalf("recovery record authority binding=%+v", r)
		}
	}
}

func TestBoundaryEffectLedgerRejectsInconsistentObservedEvidence(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterEffectObserved)
	record, err := c.Execute(identity)
	if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectObserved {
		t.Fatalf("observed setup record=%+v err=%v", record, err)
	}
	observed := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if !observed.EffectObserved || observed.Committed || observed.Evidence.Result != "present" {
		t.Fatalf("observed ledger setup=%+v", observed)
	}
	tampered := observed
	tampered.Evidence.Result = "tampered-present"
	assertLedgerMutationRejected(t, journal, effect, tampered, ErrExternalEffectConflict)
}

func TestBoundaryNoPublicEffectLedgerMutationMethod(t *testing.T) {
	journal := NewInMemoryJournal()
	typ := reflect.TypeOf(journal)
	if _, ok := typ.MethodByName("RecordEffectEntry"); ok {
		t.Fatal("InMemoryJournal still exposes public RecordEffectEntry")
	}
	entryType := reflect.TypeOf(EffectLedgerEntry{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		for j := 0; j < m.Type.NumIn(); j++ {
			if m.Type.In(j) == entryType {
				t.Fatalf("exported journal method %s accepts EffectLedgerEntry directly", m.Name)
			}
		}
	}
}

func TestBoundaryNewOwnerRetryAfterTakeoverIncrementsCumulativeCount(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceededAckLost)
	first, err := c.Execute(identity)
	if !errors.Is(err, ErrEffectAmbiguous) || first.State != StateReconciliationRequired {
		t.Fatalf("first attempt record=%+v err=%v", first, err)
	}
	beforeTakeover := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if beforeTakeover.ExecutionCount != 1 || beforeTakeover.Identity.FencingGeneration != 7 {
		t.Fatalf("first ledger=%+v", beforeTakeover)
	}
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	identity8 := identity
	identity8.FencingGeneration = 8
	newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: counter, Effect: effect}
	if _, err := newOwner.AuthorizeRetry(identity8, absenceEvidence(identity8, 1)); err != nil {
		t.Fatalf("new owner authorize retry err=%v", err)
	}
	effect.SetFault(FaultEffectSucceeded)
	completed, err := newOwner.Execute(identity8)
	if err != nil || completed.State != StateCompletionDurable || completed.ExecutionAttempt != 2 || completed.RecoveryOwner != "recovery-2" || completed.RecoveryGeneration != 2 || completed.FencingGeneration != 8 {
		t.Fatalf("new owner retry record=%+v err=%v", completed, err)
	}
	if effect.InvocationCount() != 2 || effect.ExecutionCount(identity.ExternalEffectID) != 2 {
		t.Fatalf("retry invocation=%d effect count=%d want 2/2", effect.InvocationCount(), effect.ExecutionCount(identity.ExternalEffectID))
	}
	snapshot := journal.CloneSnapshot()
	ledger := snapshot.EffectLedger[identity.ExternalEffectID]
	if ledger.AuthorizedAttempt != 2 || ledger.ActualAttempt != 2 || ledger.ExecutionCount != 2 || ledger.Status != EffectSucceeded || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed {
		t.Fatalf("retry ledger=%+v", ledger)
	}
	if ledger.Identity.FencingGeneration != 8 || ledger.AuthorizationID == beforeTakeover.AuthorizationID || ledger.AuthorizationRecord == beforeTakeover.AuthorizationRecord {
		t.Fatalf("retry ledger authority binding=%+v before=%+v", ledger, beforeTakeover)
	}
	assertCanonicalHistory(t, journal, identity.OperationID)
}

func TestBoundaryEffectLedgerExactPendingDuplicateAcceptedWithoutMutation(t *testing.T) {
	_, journal, _, effect, _, pending := pendingLedgerSetup(t)
	before := journal.CloneSnapshot()
	beforeHistory, err := journal.History(pending.Identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	invocations := effect.InvocationCount()
	if err := recordEffectEntryForTest(journal, pending); err != nil {
		t.Fatalf("exact pending duplicate rejected: %v", err)
	}
	after := journal.CloneSnapshot()
	afterHistory, err := journal.History(pending.Identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeHistory, afterHistory) || effect.InvocationCount() != invocations {
		t.Fatalf("exact pending duplicate mutated journal or executor")
	}
}

func TestBoundaryEffectLedgerConcurrentNewAttemptPublication(t *testing.T) {
	// Two concurrent attempts to publish the same new pending attempt either
	// accept the exact duplicate or reject a conflicting count; the durable
	// ledger and history must match a single accepted entry.
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceededAckLost)
	if _, err := c.Execute(identity); !errors.Is(err, ErrEffectAmbiguous) {
		t.Fatalf("ambiguous setup err=%v", err)
	}
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	identity8 := identity
	identity8.FencingGeneration = 8
	newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: counter, Effect: effect}
	if _, err := newOwner.AuthorizeRetry(identity8, absenceEvidence(identity8, 1)); err != nil {
		t.Fatal(err)
	}
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterExecutionAdmission)
	record, err := newOwner.Execute(identity8)
	if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectStarted {
		t.Fatalf("pending retry record=%+v err=%v", record, err)
	}
	pending := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if pending.AuthorizedAttempt != 2 || pending.ExecutionCount != 1 || pending.Status != EffectPending {
		t.Fatalf("pending retry ledger=%+v", pending)
	}
	before := journal.CloneSnapshot()
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- recordEffectEntryForTest(journal, pending)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("exact new-attempt duplicate rejected: %v", err)
		}
	}
	after := journal.CloneSnapshot()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("concurrent new-attempt publication mutated journal")
	}
}

func TestBoundaryEffectLedgerExactUnknownDuplicateAcceptedWithoutMutation(t *testing.T) {
	journal, _, _, identity := captureUnconsumedAuthorization(t)
	entry, ok := journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
	if !ok || entry.Status != EffectUnknown || entry.InvocationStarted || entry.ExecutionCount != 0 {
		t.Fatalf("unknown ledger setup=%+v ok=%v", entry, ok)
	}
	before := journal.CloneSnapshot()
	beforeHistory, err := journal.History(identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordEffectEntryForTest(journal, entry); err != nil {
		t.Fatalf("exact unknown duplicate rejected: %v", err)
	}
	after := journal.CloneSnapshot()
	afterHistory, err := journal.History(identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeHistory, afterHistory) {
		t.Fatalf("exact unknown duplicate mutated journal")
	}
}
