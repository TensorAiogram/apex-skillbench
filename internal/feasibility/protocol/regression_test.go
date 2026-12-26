package protocol

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func testIdentity() OperationIdentity {
	return OperationIdentity{AttemptID: "attempt-1", ProtocolEpoch: 1, OperationID: "op-1", ExternalEffectID: "effect-1", IdempotencyKey: "idem-1", EffectFingerprint: "fingerprint-1", IntentDigest: "intent-1", FencingGeneration: 7}
}

func prepared(t *testing.T) (*RecoveryCoordinator, *InMemoryJournal, *FakeMonotonicCounter, *FakeEffectExecutor, OperationIdentity) {
	t.Helper()
	journal := NewInMemoryJournal()
	counter := NewFakeMonotonicCounter(10)
	effect := NewFakeEffectExecutor()
	identity := testIdentity()
	c := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: effect}
	if _, err := c.Prepare(identity); err != nil {
		t.Fatal(err)
	}
	return c, journal, counter, effect, identity
}

func advanceToEffect(t *testing.T, c *RecoveryCoordinator, identity OperationIdentity, counter *FakeMonotonicCounter) {
	t.Helper()
	if _, err := c.AdvanceIntent(identity); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AdvanceCounter(identity, counter.ReadValue()); err != nil {
		t.Fatal(err)
	}
}

func TestAtomicOperationCreationAndCallerIsolation(t *testing.T) {
	for _, boundary := range []JournalFailureBoundary{"", FailureBeforePrepared, FailureAfterPrepared, FailureBeforeIntent, FailureDuringDigest, FailureBeforePublication} {
		journal := NewInMemoryJournal()
		journal.SetFailureBoundary(boundary)
		identity := testIdentity()
		lease := Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1}
		record, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: lease})
		if boundary == "" {
			if err != nil || record.State != StateIntentDurable {
				t.Fatalf("boundary=%q record=%+v err=%v", boundary, record, err)
			}
			identity.OperationID = "mutated"
			view, ok, lookupErr := journal.Lookup("op-1")
			if lookupErr != nil || !ok || view.Identity.OperationID != "op-1" {
				t.Fatalf("caller mutation changed identity: view=%+v err=%v", view, lookupErr)
			}
			view.Identity.AttemptID = "mutated"
			view2, ok, _ := journal.Lookup("op-1")
			if !ok || view2.Identity.AttemptID != "attempt-1" {
				t.Fatalf("returned view mutation changed authority: %+v", view2)
			}
			continue
		}
		if err == nil {
			t.Fatalf("failure boundary %q unexpectedly accepted", boundary)
		}
		if _, ok, _ := journal.Lookup(identity.OperationID); ok {
			t.Fatalf("failure boundary %q published partial operation", boundary)
		}
		if journal.Sequence() != 0 {
			t.Fatalf("failure boundary %q consumed sequence: %d", boundary, journal.Sequence())
		}
	}
}

func TestDuplicateAndConflictSemantics(t *testing.T) {
	journal := NewInMemoryJournal()
	identity := testIdentity()
	lease := Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1}
	intent, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: lease})
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: lease})
	if !errors.Is(err, ErrDuplicateRecord) || duplicate.JournalSequence != intent.JournalSequence {
		t.Fatalf("duplicate=%+v err=%v", duplicate, err)
	}
	conflictIdentity := identity
	conflictIdentity.AttemptID = "attempt-2"
	if _, err := journal.CreateOperationWithIntent(CreationRequest{Identity: conflictIdentity, Lease: lease}); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("conflicting creation err=%v", err)
	}
}

func TestCompleteDuplicateFieldComparison(t *testing.T) {
	journal := NewInMemoryJournal()
	identity := testIdentity()
	lease := Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1}
	intent, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: lease})
	if err != nil {
		t.Fatal(err)
	}
	base := intent
	if !EquivalentTransition(base, base.CopyForJournal()) {
		t.Fatal("exact record not equivalent")
	}
	mutations := []struct {
		name   string
		mutate func(*Record)
	}{
		{"evidence", func(r *Record) { r.EvidenceDigest = "changed" }},
		{"owner", func(r *Record) { r.RecoveryOwner = "changed" }},
		{"counter-request", func(r *Record) { r.CounterRequestID = "changed" }},
		{"attempt", func(r *Record) { r.ExecutionAttempt++ }},
		{"fingerprint", func(r *Record) { r.Identity.EffectFingerprint = "changed" }},
		{"effect-id", func(r *Record) { r.Identity.ExternalEffectID = "changed" }},
		{"attempt-id", func(r *Record) { r.Identity.AttemptID = "changed" }},
		{"epoch", func(r *Record) { r.Identity.ProtocolEpoch++ }},
		{"sequence", func(r *Record) { r.JournalSequence++ }},
		{"previous", func(r *Record) { r.PreviousDigest = "changed" }},
		{"record-digest", func(r *Record) { r.RecordDigest = "changed" }},
		{"transition-type", func(r *Record) { r.TransitionType = TransitionEffectStarted }},
	}
	for _, mutation := range mutations {
		changed := base
		mutation.mutate(&changed)
		if EquivalentTransition(base, changed) {
			t.Fatalf("%s mutation considered equivalent", mutation.name)
		}
	}
}

func TestSequenceOverflowAndRollbackFailClosed(t *testing.T) {
	journal := NewInMemoryJournal()
	journal.mu.Lock()
	journal.highest = math.MaxUint64
	journal.mu.Unlock()
	identity := testIdentity()
	if _, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1}}); !errors.Is(err, ErrSequenceExhausted) {
		t.Fatalf("overflow err=%v", err)
	}

	journal = NewInMemoryJournal()
	identity = testIdentity()
	intent, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.RollbackToSequence(1); !errors.Is(err, ErrRollbackDetected) {
		t.Fatalf("rollback err=%v", err)
	}
	snapshot := journal.CloneSnapshot()
	if snapshot.Rollback.Status != RollbackDetectedStatus || len(snapshot.Rollback.MissingRanges) == 0 {
		t.Fatalf("rollback snapshot lost: %+v", snapshot.Rollback)
	}
	if _, err := journal.AppendTransition(intent); !errors.Is(err, ErrRollbackDetected) {
		t.Fatalf("append after rollback err=%v", err)
	}
}

func TestTakeoverAtomicAndConcurrentOneWinner(t *testing.T) {
	c, journal, _, _, identity := prepared(t)
	barrier := make(chan struct{})
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var once sync.Once
	winners := 0
	for i := 0; i < 2; i++ {
		owner := "recovery-2"
		if i == 1 {
			owner = "recovery-3"
		}
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			<-start
			lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, owner)
			if err == nil && lease.RecoveryOwner == owner {
				mu.Lock()
				winners++
				mu.Unlock()
			}
			once.Do(func() { close(barrier) })
		}(owner)
	}
	close(start)
	<-barrier
	wg.Wait()
	if winners != 1 {
		t.Fatalf("takeover winners=%d", winners)
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if view.FencingGeneration != 8 || view.Identity.FencingGeneration != 8 {
		t.Fatalf("identity fencing not rebound: %+v", view)
	}
	if _, err := c.AdvanceIntent(identity); !errors.Is(err, ErrStaleOwner) && !errors.Is(err, ErrStaleFencing) {
		t.Fatalf("old coordinator err=%v", err)
	}
}

func TestCounterLedgerLostAckNoSecondIncrement(t *testing.T) {
	c, journal, counter, _, identity := prepared(t)
	counter.SetFault(CounterLostAck)
	record, err := c.AdvanceCounter(identity, 10)
	if record.State != StateReconciliationRequired {
		t.Fatalf("lost ack record=%+v err=%v", record, err)
	}
	calls := counter.AdvanceCalls()
	if calls != 1 {
		t.Fatalf("advance calls=%d", calls)
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	for id, req := range view.CounterRequests {
		if req.CounterRequestID != id || req.RequestedGeneration != 11 || req.State == CounterRequestCreated {
			t.Fatalf("counter request=%+v", req)
		}
	}
	counter.SetFault(CounterSuccess)
	if _, err := c.AdvanceCounter(identity, 10); err == nil {
		t.Fatal("lost acknowledgement was incremented twice")
	}
}

func TestCounterFailBeforeResetAndUnavailable(t *testing.T) {
	counter := NewFakeMonotonicCounter(10)
	counter.SetFault(CounterFailBeforeIncrement)
	got, err := counter.AdvanceFrom(10, 11)
	if !errors.Is(err, ErrCounterUnavailable) || got != 10 || counter.OutstandingRequest() != 0 {
		t.Fatalf("fail-before got=%d err=%v outstanding=%d", got, err, counter.OutstandingRequest())
	}
	counter.SetFault(CounterReset)
	got, err = counter.AdvanceFrom(10, 11)
	if !errors.Is(err, ErrResetDetected) || got != 0 {
		t.Fatalf("reset got=%d err=%v", got, err)
	}
	counter.SetFault(CounterUnavailableReadback)
	if _, err := counter.Read(); !errors.Is(err, ErrCounterUnavailable) {
		t.Fatalf("readback err=%v", err)
	}
}

func TestEffectMissingEntryUnknownAndReplayRejected(t *testing.T) {
	effect := NewFakeEffectExecutor()
	identity := testIdentity()
	status, err := effect.Observe(EffectObservation{AttemptID: identity.AttemptID, ProtocolEpoch: identity.ProtocolEpoch, OperationID: identity.OperationID, ExternalEffectID: identity.ExternalEffectID, EffectFingerprint: identity.EffectFingerprint, ExecutionAttempt: 1})
	if err != nil || status != EffectUnknown {
		t.Fatalf("missing entry status=%s err=%v", status, err)
	}

	c, _, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	if _, err := c.Execute(identity); err != nil {
		t.Fatal(err)
	}
	auth, ok := effect.LastAuthorization()
	if !ok {
		t.Fatal("valid execution did not produce a journal authorization")
	}
	invocations := effect.InvocationCount()
	if _, err := effect.Execute(auth); !errors.Is(err, ErrExecutionAuthorizationReplay) {
		t.Fatalf("replayed authorization err=%v", err)
	}
	bad := auth
	bad.EffectFingerprint = "different"
	if _, err := effect.Execute(bad); !errors.Is(err, ErrExecutionAuthorizationInvalid) {
		t.Fatalf("fingerprint mismatch err=%v", err)
	}
	if effect.InvocationCount() != invocations {
		t.Fatalf("invalid authorization invoked effect: before=%d after=%d", invocations, effect.InvocationCount())
	}
}

func TestStructuredEvidenceAndRetryAuthorization(t *testing.T) {
	c, _, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceededAckLost)
	_, err := c.Execute(identity)
	if !errors.Is(err, ErrEffectAmbiguous) {
		t.Fatalf("execute err=%v", err)
	}
	good := Evidence{EvidenceID: "absence-1", AttemptID: identity.AttemptID, ProtocolEpoch: identity.ProtocolEpoch, OperationID: identity.OperationID, ExternalEffectID: identity.ExternalEffectID, EffectFingerprint: identity.EffectFingerprint, ExecutionAttempt: 1, ObserverID: "fake-executor", ObservationType: ObservationEffectAbsent, Result: "absent", Assurance: AssuranceModelOnly, EvidenceDigest: "absence-1"}
	retry, err := c.AuthorizeRetry(identity, good)
	if err != nil || retry.State != StateAbsenceProven || retry.ExecutionAttempt != 2 {
		t.Fatalf("retry=%+v err=%v", retry, err)
	}
	bad := good
	bad.Assurance = AssuranceAuthenticated
	if _, err := c.AuthorizeRetry(identity, bad); !errors.Is(err, ErrEvidenceInvalid) {
		t.Fatalf("assurance promotion err=%v", err)
	}
	effect.SetFault(FaultEffectSucceeded)
	if _, err := c.Execute(identity); err != nil {
		t.Fatalf("exact retry rejected: %v", err)
	}
}

func TestConcurrentExecuteHasExactlyOneStart(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := c.Execute(identity); err == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if successes != 1 {
		t.Fatalf("execute successes=%d", successes)
	}
	started := 0
	history, err := journal.History(identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range history {
		if record.State == StateEffectStarted {
			started++
		}
	}
	if started != 1 || effect.InvocationCount() != 1 {
		t.Fatalf("started=%d invocations=%d", started, effect.InvocationCount())
	}
}

func TestTerminalRecoveryIdempotency(t *testing.T) {
	c, _, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	if _, err := c.Execute(identity); err != nil {
		t.Fatal(err)
	}
	first, err := c.Recover(identity)
	if err != nil || first.State != StateCompletionDurable {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	second, err := c.Recover(identity)
	if err != nil || second.JournalSequence != first.JournalSequence || second.State != first.State {
		t.Fatalf("second=%+v err=%v", second, err)
	}
}
