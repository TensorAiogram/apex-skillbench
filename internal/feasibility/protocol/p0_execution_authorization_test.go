package protocol

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

type captureExecutor struct {
	mu     sync.Mutex
	auth   ExecutionAuthorization
	called int
}

func (e *captureExecutor) bindJournal(*InMemoryJournal) {}
func (e *captureExecutor) Execute(auth ExecutionAuthorization) (EffectStatus, error) {
	e.mu.Lock()
	e.auth = auth
	e.called++
	e.mu.Unlock()
	return EffectNone, errors.New("capture executor does not invoke")
}
func (e *captureExecutor) Observe(EffectObservation) (EffectStatus, error) {
	return EffectUnknown, nil
}

func captureUnconsumedAuthorization(t *testing.T) (*InMemoryJournal, *FakeEffectExecutor, ExecutionAuthorization, OperationIdentity) {
	t.Helper()
	journal := NewInMemoryJournal()
	counter := NewFakeMonotonicCounter(10)
	executor := &captureExecutor{}
	identity := testIdentity()
	coordinator := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: executor}
	if _, err := coordinator.Prepare(identity); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.AdvanceIntent(identity); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.AdvanceCounter(identity, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.Execute(identity); !errors.Is(err, ErrExecutionAuthorizationInvalid) {
		t.Fatalf("capture execution err=%v", err)
	}
	executor.mu.Lock()
	auth := executor.auth
	executor.mu.Unlock()
	if auth.AuthorizationID == "" || auth.journal != journal {
		t.Fatalf("captured authorization is not journal-issued: %+v", auth)
	}
	fake := NewFakeEffectExecutorWithJournal(journal)
	return journal, fake, auth, identity
}

func TestP0CExecutorRejectsFabricatedAndMutatedAuthorizations(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ExecutionAuthorization)
	}{
		{"zero authorization", func(a *ExecutionAuthorization) { *a = ExecutionAuthorization{} }},
		{"fabricated authorization id", func(a *ExecutionAuthorization) { a.AuthorizationID = "exec-auth-fabricated" }},
		{"missing journal binding", func(a *ExecutionAuthorization) { a.journal = nil }},
		{"cross attempt", func(a *ExecutionAuthorization) { a.AttemptID = "attempt-other" }},
		{"cross protocol epoch", func(a *ExecutionAuthorization) { a.ProtocolEpoch = 2 }},
		{"cross operation", func(a *ExecutionAuthorization) { a.OperationID = "op-other" }},
		{"cross external effect", func(a *ExecutionAuthorization) { a.ExternalEffectID = "effect-other" }},
		{"changed effect fingerprint", func(a *ExecutionAuthorization) { a.EffectFingerprint = "fingerprint-other" }},
		{"higher execution attempt", func(a *ExecutionAuthorization) { a.ExecutionAttempt = 9 }},
		{"stale owner", func(a *ExecutionAuthorization) { a.Owner = "recovery-other" }},
		{"stale recovery generation", func(a *ExecutionAuthorization) { a.RecoveryGeneration = 2 }},
		{"stale fencing generation", func(a *ExecutionAuthorization) { a.FencingGeneration = 8 }},
		{"forged retry binding", func(a *ExecutionAuthorization) { a.RetryAuthorizationID = "retry-forged" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, fake, auth, _ := captureUnconsumedAuthorization(t)
			mutated := auth
			tc.mutate(&mutated)
			if _, err := fake.Execute(mutated); !errors.Is(err, ErrExecutionAuthorizationInvalid) {
				t.Fatalf("invalid authorization err=%v", err)
			}
			if fake.InvocationCount() != 0 {
				t.Fatalf("invalid authorization invoked effect %d times", fake.InvocationCount())
			}
			if fake.ExecutionCount(auth.ExternalEffectID) != 0 {
				t.Fatalf("invalid authorization recorded fake effect state")
			}
		})
	}
}

func TestP0CStaleAuthorityRejectedAtInvocation(t *testing.T) {
	t.Run("stale owner after takeover", func(t *testing.T) {
		journal, fake, auth, identity := captureUnconsumedAuthorization(t)
		if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
			t.Fatal(err)
		}
		if _, err := fake.Execute(auth); !errors.Is(err, ErrStaleOwner) {
			t.Fatalf("stale owner err=%v", err)
		}
		if fake.InvocationCount() != 0 {
			t.Fatalf("stale owner invoked effect %d times", fake.InvocationCount())
		}
	})

	t.Run("stale recovery generation", func(t *testing.T) {
		journal, fake, auth, identity := captureUnconsumedAuthorization(t)
		journal.mu.Lock()
		view := journal.operations[identity.OperationID]
		view.Lease.RecoveryGeneration++
		journal.mu.Unlock()
		if _, err := fake.Execute(auth); !errors.Is(err, ErrStaleOwner) {
			t.Fatalf("stale recovery generation err=%v", err)
		}
		if fake.InvocationCount() != 0 {
			t.Fatalf("stale recovery generation invoked effect %d times", fake.InvocationCount())
		}
	})

	t.Run("stale fencing generation", func(t *testing.T) {
		journal, fake, auth, identity := captureUnconsumedAuthorization(t)
		journal.mu.Lock()
		view := journal.operations[identity.OperationID]
		view.FencingGeneration++
		journal.mu.Unlock()
		if _, err := fake.Execute(auth); !errors.Is(err, ErrStaleFencing) {
			t.Fatalf("stale fencing generation err=%v", err)
		}
		if fake.InvocationCount() != 0 {
			t.Fatalf("stale fencing generation invoked effect %d times", fake.InvocationCount())
		}
	})
}

func TestP0CValidAuthorizationSingleUseAndReplayRejected(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	completed, err := c.Execute(identity)
	if err != nil || completed.State != StateCompletionDurable {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
	auth, ok := effect.LastAuthorization()
	if !ok {
		t.Fatal("missing valid execution authorization")
	}
	if auth.AttemptID != identity.AttemptID || auth.ProtocolEpoch != identity.ProtocolEpoch || auth.OperationID != identity.OperationID || auth.ExternalEffectID != identity.ExternalEffectID || auth.EffectFingerprint != identity.EffectFingerprint || auth.ExecutionAttempt != 1 || auth.Owner != "recovery-1" || auth.RecoveryGeneration != 1 || auth.FencingGeneration != 7 || auth.RetryAuthorizationID != "" {
		t.Fatalf("authorization binding mismatch: %+v", auth)
	}
	snapshot := journal.CloneSnapshot()
	issued, ok := snapshot.ExecutionAuthorizations[auth.AuthorizationID]
	if !ok || !issued.Consumed || !issued.InvocationStarted {
		t.Fatalf("authorization lifecycle not journal-owned: %+v", snapshot.ExecutionAuthorizations)
	}
	if len(snapshot.ExecutionAuthorizations) != 1 {
		t.Fatalf("execution authorizations=%d want=1", len(snapshot.ExecutionAuthorizations))
	}
	ledger, ok := snapshot.EffectLedger[identity.ExternalEffectID]
	if !ok || ledger.Status != EffectSucceeded || ledger.ActualAttempt != 1 || ledger.AuthorizedAttempt != 1 || ledger.ExecutionCount != 1 || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed || ledger.AuthorizationID != auth.AuthorizationID {
		t.Fatalf("effect ledger mismatch: %+v", ledger)
	}
	if len(snapshot.EffectLedger) != 1 {
		t.Fatalf("effect ledger entries=%d want=1", len(snapshot.EffectLedger))
	}
	invocations := effect.InvocationCount()
	if _, err := effect.Execute(auth); !errors.Is(err, ErrExecutionAuthorizationReplay) {
		t.Fatalf("replay err=%v", err)
	}
	if effect.InvocationCount() != invocations {
		t.Fatalf("replay invoked effect: before=%d after=%d", invocations, effect.InvocationCount())
	}
}

func TestP0CAppendTransitionCannotForgeAuthorizedStates(t *testing.T) {
	journal, identity, intent := newIntentOperation(t)
	for _, state := range []State{StateEffectAuthorized, StateEffectStarted} {
		record := Record{
			Identity:           identity,
			TransitionType:     transitionTypeForStateMust(t, state),
			State:              state,
			ExecutionAttempt:   1,
			ExecutionCount:     0,
			RecoveryOwner:      "recovery-1",
			RecoveryGeneration: 1,
			FencingGeneration:  identity.FencingGeneration,
			EvidenceDigest:     "forged:" + string(state),
			EvidenceAssurance:  AssuranceModelOnly,
		}
		if _, err := journal.AppendTransition(record); !errors.Is(err, ErrExecutionAuthorizationInvalid) {
			t.Fatalf("forged %s err=%v", state, err)
		}
	}
	absence := Record{
		Identity:           identity,
		TransitionType:     TransitionRetryAuthorized,
		State:              StateAbsenceProven,
		ExecutionAttempt:   2,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  identity.FencingGeneration,
		EvidenceDigest:     "forged:absence",
		EvidenceAssurance:  AssuranceModelOnly,
	}
	// StateAbsenceProven is only reachable through a journal-issued retry
	// authorization. A direct append without one is rejected.
	if _, err := journal.AppendTransition(absence); !errors.Is(err, ErrRetryUnauthorized) {
		t.Fatalf("forged absence proof err=%v", err)
	}
	counterForged := Record{
		Identity:           identity,
		TransitionType:     TransitionCounterAdvancementRequested,
		State:              StateTPMAdvancementRequested,
		ExecutionAttempt:   1,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  identity.FencingGeneration,
		EvidenceDigest:     "forged:counter",
		EvidenceAssurance:  AssuranceModelOnly,
	}
	if _, err := journal.AppendTransition(counterForged); !errors.Is(err, ErrCounterRequestConflict) {
		t.Fatalf("forged counter request transition err=%v", err)
	}
	assertJournalUnchanged(t, journal, identity, intent)
}

func transitionTypeForStateMust(t *testing.T, state State) TransitionType {
	t.Helper()
	tt, ok := transitionTypeForState(state)
	if !ok {
		t.Fatalf("no transition type for %s", state)
	}
	return tt
}

func TestP0CExecutorHasNoRecordAuthorizationAPIPublic(t *testing.T) {
	typ := reflect.TypeOf(&FakeEffectExecutor{})
	execute, ok := typ.MethodByName("Execute")
	if !ok {
		t.Fatal("FakeEffectExecutor.Execute missing")
	}
	if execute.Type.NumIn() != 2 || execute.Type.In(1) != reflect.TypeOf(ExecutionAuthorization{}) {
		t.Fatalf("Execute accepts %v, want ExecutionAuthorization", execute.Type.In(1))
	}
	recordType := reflect.TypeOf(Record{})
	for i := 0; i < typ.NumMethod(); i++ {
		method := typ.Method(i)
		for p := 1; p < method.Type.NumIn(); p++ {
			if method.Type.In(p) == recordType {
				t.Fatalf("public method %s accepts Record as authorization input", method.Name)
			}
		}
	}
}

func TestP0CReservedStatesRequireJournalTransactions(t *testing.T) {
	t.Run("forged effect observed and completion rejected", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceeded)
		journal.SetFailureBoundary(FailureAfterExecutionAdmission)
		if _, err := c.Execute(identity); !errors.Is(err, ErrJournalCorrupt) {
			t.Fatalf("admission boundary err=%v", err)
		}
		view, ok, err := journal.Lookup(identity.OperationID)
		if err != nil || !ok || view.Latest.State != StateEffectStarted {
			t.Fatalf("view=%+v err=%v", view, err)
		}
		evidence := modelEvidence(identity, 1, "forged-observed", "forged-observed", ObservationEffectPresent, "present")
		forgedObserved := Record{
			Identity:                 identity.Copy(),
			TransitionType:           TransitionEffectObserved,
			State:                    StateEffectObserved,
			ExecutionAttempt:         1,
			ExecutionCount:           1,
			RecoveryOwner:            "recovery-1",
			RecoveryGeneration:       1,
			FencingGeneration:        identity.FencingGeneration,
			Evidence:                 evidence,
			EvidenceID:               evidence.EvidenceID,
			EvidenceDigest:           evidence.EvidenceDigest,
			EvidenceAssurance:        AssuranceModelOnly,
			ObservationType:          evidence.ObservationType,
			ExecutionAuthorizationID: view.Latest.ExecutionAuthorizationID,
		}
		if _, err := journal.AppendTransition(forgedObserved); !errors.Is(err, ErrExecutionAuthorizationInvalid) {
			t.Fatalf("forged observed err=%v", err)
		}
		after, _, _ := journal.Lookup(identity.OperationID)
		if after.Latest.State != StateEffectStarted || after.Latest.ExecutionAuthorizationID != view.Latest.ExecutionAuthorizationID {
			t.Fatalf("forged observed mutated journal: %+v", after)
		}
		if effect.InvocationCount() != 0 || journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID].Status != EffectPending {
			t.Fatal("forged observed changed effect invocation or ledger")
		}
	})

	t.Run("forged completion from observed rejected", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceeded)
		journal.SetFailureBoundary(FailureAfterEffectObserved)
		if _, err := c.Execute(identity); !errors.Is(err, ErrJournalCorrupt) {
			t.Fatalf("observed boundary err=%v", err)
		}
		view, _, _ := journal.Lookup(identity.OperationID)
		if view.Latest.State != StateEffectObserved {
			t.Fatalf("unexpected setup state: %s", view.Latest.State)
		}
		forged := Record{
			Identity:                 identity.Copy(),
			TransitionType:           TransitionCompletionDurable,
			State:                    StateCompletionDurable,
			ExecutionAttempt:         view.Latest.ExecutionAttempt,
			ExecutionCount:           view.Latest.ExecutionCount,
			RecoveryOwner:            "recovery-1",
			RecoveryGeneration:       1,
			FencingGeneration:        identity.FencingGeneration,
			Evidence:                 view.Latest.Evidence,
			EvidenceID:               view.Latest.EvidenceID,
			EvidenceDigest:           view.Latest.EvidenceDigest,
			EvidenceAssurance:        AssuranceModelOnly,
			ObservationType:          view.Latest.ObservationType,
			ExecutionAuthorizationID: view.Latest.ExecutionAuthorizationID,
		}
		if _, err := journal.AppendTransition(forged); !errors.Is(err, ErrExecutionAuthorizationInvalid) {
			t.Fatalf("forged completion err=%v", err)
		}
		after, _, _ := journal.Lookup(identity.OperationID)
		if after.Latest.State != StateEffectObserved {
			t.Fatalf("forged completion mutated state: %s", after.Latest.State)
		}
	})
}

func TestP0CReservedCounterTransitionsRequireJournalTransactions(t *testing.T) {
	journal, identity, _ := newIntentOperation(t)
	req := validCounterRequest(identity, 10)
	created, err := journal.RecordCounterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	requested := created
	requested.State = CounterAdvancementRequested
	if _, err := journal.UpdateCounterRequest(requested); err != nil {
		t.Fatal(err)
	}
	forgeRequested := Record{
		Identity:           identity.Copy(),
		TransitionType:     TransitionCounterAdvancementRequested,
		State:              StateTPMAdvancementRequested,
		ExecutionAttempt:   1,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  identity.FencingGeneration,
		CounterRequestID:   created.CounterRequestID,
		EvidenceID:         created.CounterRequestID,
		EvidenceDigest:     created.RequestDigest,
		EvidenceAssurance:  AssuranceModelOnly,
	}
	if _, err := journal.AppendTransition(forgeRequested); !errors.Is(err, ErrCounterRequestConflict) {
		t.Fatalf("forged requested err=%v", err)
	}
	lost := requested
	lost.State = CounterAdvancementLostAck
	lost.ObservedGeneration = lost.RequestedGeneration
	if _, err := journal.UpdateCounterRequest(lost); err != nil {
		t.Fatal(err)
	}
	forgeConfirmed := forgeRequested
	forgeConfirmed.TransitionType = TransitionCounterAdvancementConfirmed
	forgeConfirmed.State = StateTPMAdvancementConfirmed
	forgeConfirmed.CounterGeneration = lost.RequestedGeneration
	if _, err := journal.AppendTransition(forgeConfirmed); !errors.Is(err, ErrCounterRequestConflict) {
		t.Fatalf("forged confirmed err=%v", err)
	}
	view, _, _ := journal.Lookup(identity.OperationID)
	if view.Latest.State != StateIntentDurable || view.CounterGeneration != 0 {
		t.Fatalf("forged counter transition mutated view: %+v", view)
	}
}
