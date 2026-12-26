package protocol

import (
	"errors"
	"sync"
	"testing"
)

func absenceEvidence(identity OperationIdentity, attempt uint64) Evidence {
	return Evidence{
		EvidenceID:        "absence-1",
		AttemptID:         identity.AttemptID,
		ProtocolEpoch:     identity.ProtocolEpoch,
		OperationID:       identity.OperationID,
		ExternalEffectID:  identity.ExternalEffectID,
		EffectFingerprint: identity.EffectFingerprint,
		ExecutionAttempt:  attempt,
		ObserverID:        "fake-observer",
		ObservationType:   ObservationEffectAbsent,
		Result:            "absent",
		Assurance:         AssuranceModelOnly,
		EvidenceDigest:    "absence-digest-1",
	}
}

func ambiguousExecutionSetup(t *testing.T) (*RecoveryCoordinator, *InMemoryJournal, *FakeMonotonicCounter, *FakeEffectExecutor, OperationIdentity) {
	t.Helper()
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceededAckLost)
	record, err := c.Execute(identity)
	if !errors.Is(err, ErrEffectAmbiguous) || record.State != StateReconciliationRequired {
		t.Fatalf("ambiguous execute record=%+v err=%v", record, err)
	}
	return c, journal, counter, effect, identity
}

func TestP0DRetryRequiresExplicitValidAbsenceEvidence(t *testing.T) {
	c, journal, _, effect, identity := ambiguousExecutionSetup(t)
	snapshot := journal.CloneSnapshot()
	if len(snapshot.RetryAuthorizations) != 0 {
		t.Fatalf("retry authorization issued without absence proof: %+v", snapshot.RetryAuthorizations)
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok || view.RetryAuthorizationID != "" {
		t.Fatalf("view=%+v err=%v", view, err)
	}

	// An ambiguous/unknown observation cannot authorize retry.
	recovered, err := c.Recover(identity)
	if !errors.Is(err, ErrEffectAmbiguous) || recovered.State != StateReconciliationRequired {
		t.Fatalf("recover record=%+v err=%v", recovered, err)
	}
	snapshot = journal.CloneSnapshot()
	if len(snapshot.RetryAuthorizations) != 0 {
		t.Fatalf("ambiguous recovery authorized retry: %+v", snapshot.RetryAuthorizations)
	}
	beforeSequence := journal.Sequence()

	valid := absenceEvidence(identity, 1)
	invalidCases := []struct {
		name   string
		mutate func(*Evidence)
	}{
		{"unknown observation", func(e *Evidence) { e.ObservationType = ObservationEffectUnknown }},
		{"present observation", func(e *Evidence) { e.ObservationType = ObservationEffectPresent }},
		{"authenticated assurance promotion", func(e *Evidence) { e.Assurance = AssuranceAuthenticated }},
		{"high execution attempt", func(e *Evidence) { e.ExecutionAttempt = 99 }},
		{"wrong effect fingerprint", func(e *Evidence) { e.EffectFingerprint = "fingerprint-other" }},
		{"cross attempt evidence", func(e *Evidence) { e.AttemptID = "attempt-other" }},
		{"cross operation evidence", func(e *Evidence) { e.OperationID = "op-other" }},
		{"empty evidence digest", func(e *Evidence) { e.EvidenceDigest = "" }},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			bad := valid
			tc.mutate(&bad)
			if _, err := c.AuthorizeRetry(identity, bad); !errors.Is(err, ErrEvidenceInvalid) {
				t.Fatalf("invalid evidence err=%v", err)
			}
			snapshot := journal.CloneSnapshot()
			if len(snapshot.RetryAuthorizations) != 0 || journal.Sequence() != beforeSequence {
				t.Fatalf("invalid evidence mutated journal: retries=%d seq=%d", len(snapshot.RetryAuthorizations), journal.Sequence())
			}
		})
	}

	retry, err := c.AuthorizeRetry(identity, valid)
	if err != nil || retry.State != StateAbsenceProven || retry.ExecutionAttempt != 2 || retry.RetryAuthorizationID == "" || retry.EvidenceID != valid.EvidenceID || retry.EvidenceDigest != valid.EvidenceDigest {
		t.Fatalf("retry record=%+v err=%v", retry, err)
	}
	snapshot = journal.CloneSnapshot()
	if len(snapshot.RetryAuthorizations) != 1 {
		t.Fatalf("retry authorizations=%d want=1", len(snapshot.RetryAuthorizations))
	}
	retryAuth := snapshot.RetryAuthorizations[retry.RetryAuthorizationID]
	if retryAuth.AttemptID != identity.AttemptID || retryAuth.ProtocolEpoch != identity.ProtocolEpoch || retryAuth.OperationID != identity.OperationID || retryAuth.ExternalEffectID != identity.ExternalEffectID || retryAuth.EffectFingerprint != identity.EffectFingerprint || retryAuth.Owner != "recovery-1" || retryAuth.RecoveryGeneration != 1 || retryAuth.FencingGeneration != 7 || retryAuth.ExecutionAttempt != 2 || retryAuth.EvidenceID != valid.EvidenceID || retryAuth.EvidenceDigest != valid.EvidenceDigest || retryAuth.Consumed {
		t.Fatalf("retry authorization binding mismatch: %+v", retryAuth)
	}
	if _, err := c.AuthorizeRetry(identity, valid); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second retry authorization err=%v", err)
	}
	if len(journal.CloneSnapshot().RetryAuthorizations) != 1 {
		t.Fatal("duplicate retry authorization issued")
	}
	_ = effect
}

func TestP0DMissingEffectIsUnknownNotAbsent(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterExecutionAdmission)
	started, err := c.Execute(identity)
	if !errors.Is(err, ErrJournalCorrupt) || started.State != StateEffectStarted {
		t.Fatalf("started=%+v err=%v", started, err)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("effect invoked before failure boundary: %d", effect.InvocationCount())
	}
	status, observeErr := effect.Observe(EffectObservation{AttemptID: identity.AttemptID, ProtocolEpoch: identity.ProtocolEpoch, OperationID: identity.OperationID, ExternalEffectID: identity.ExternalEffectID, EffectFingerprint: identity.EffectFingerprint, ExecutionAttempt: 1})
	if observeErr != nil || status != EffectUnknown {
		t.Fatalf("missing effect status=%s err=%v want EffectUnknown", status, observeErr)
	}
	snapshot := journal.CloneSnapshot()
	ledger := snapshot.EffectLedger[identity.ExternalEffectID]
	if ledger.Status != EffectPending || ledger.InvocationStarted || ledger.Committed {
		t.Fatalf("pending ledger not preserved: %+v", ledger)
	}

	recovered, err := c.Recover(identity)
	if !errors.Is(err, ErrEffectAmbiguous) || recovered.State != StateReconciliationRequired {
		t.Fatalf("recover record=%+v err=%v", recovered, err)
	}
	snapshot = journal.CloneSnapshot()
	if len(snapshot.RetryAuthorizations) != 0 {
		t.Fatalf("missing effect authorized retry: %+v", snapshot.RetryAuthorizations)
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok || view.RetryAuthorizationID != "" || view.ReconciliationBudget.Current != 1 {
		t.Fatalf("view after unknown recovery: %+v err=%v", view, err)
	}

	retry, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1))
	if err != nil || retry.State != StateAbsenceProven {
		t.Fatalf("explicit absence proof rejected: record=%+v err=%v", retry, err)
	}
}

func TestP0DRetryAuthorizationAtomicConsumptionAndReplay(t *testing.T) {
	c, journal, _, effect, identity := ambiguousExecutionSetup(t)
	if effect.InvocationCount() != 1 {
		t.Fatalf("initial invocation count=%d want=1", effect.InvocationCount())
	}
	retry, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := journal.CloneSnapshot()
	if retryAuth := snapshot.RetryAuthorizations[retry.RetryAuthorizationID]; retryAuth.Consumed {
		t.Fatalf("retry consumed before execution admission: %+v", retryAuth)
	}
	effect.SetFault(FaultEffectSucceeded)
	completed, err := c.Execute(identity)
	if err != nil || completed.State != StateCompletionDurable || completed.ExecutionAttempt != 2 {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
	if effect.InvocationCount() != 2 {
		t.Fatalf("invocation count=%d want=2", effect.InvocationCount())
	}
	snapshot = journal.CloneSnapshot()
	retryAuth := snapshot.RetryAuthorizations[retry.RetryAuthorizationID]
	if !retryAuth.Consumed || retryAuth.ConsumedByExecutionAuthorizationID == "" || retryAuth.ConsumedJournalSequence == 0 {
		t.Fatalf("retry authorization not consumed atomically: %+v", retryAuth)
	}
	var startedAttempt2 *Record
	startedAttempt1 := 0
	for i := range snapshot.History {
		record := snapshot.History[i]
		if record.State == StateEffectStarted {
			if record.ExecutionAttempt == 1 {
				startedAttempt1++
			}
			if record.ExecutionAttempt == 2 {
				copyRecord := record
				startedAttempt2 = &copyRecord
			}
		}
	}
	if startedAttempt1 != 1 || startedAttempt2 == nil {
		t.Fatalf("effect started records: attempt1=%d attempt2=%v", startedAttempt1, startedAttempt2)
	}
	if retryAuth.ConsumedByExecutionAuthorizationID != startedAttempt2.ExecutionAuthorizationID || retryAuth.ConsumedJournalSequence != startedAttempt2.JournalSequence {
		t.Fatalf("retry consumption binding mismatch: retry=%+v started=%+v", retryAuth, startedAttempt2)
	}
	execAuth := snapshot.ExecutionAuthorizations[startedAttempt2.ExecutionAuthorizationID]
	if !execAuth.Consumed || !execAuth.InvocationStarted || execAuth.ExecutionAttempt != 2 || execAuth.RetryAuthorizationID != retry.RetryAuthorizationID {
		t.Fatalf("execution authorization binding mismatch: %+v", execAuth)
	}
	ledger := snapshot.EffectLedger[identity.ExternalEffectID]
	if ledger.AuthorizedAttempt != 2 || ledger.ActualAttempt != 2 || ledger.ExecutionCount != 2 || ledger.Status != EffectSucceeded || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed {
		t.Fatalf("effect ledger after retry: %+v", ledger)
	}
	if _, err := c.Execute(identity); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("retry replay err=%v", err)
	}
	if effect.InvocationCount() != 2 {
		t.Fatalf("replayed retry invoked effect: count=%d", effect.InvocationCount())
	}
	if _, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 2)); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("retry authorization replay err=%v", err)
	}
}

func TestP0DStaleCoordinatorCannotConsumeRetry(t *testing.T) {
	c, journal, _, effect, identity := ambiguousExecutionSetup(t)
	retry, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Execute(identity); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("stale coordinator execute err=%v", err)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("stale coordinator invoked retry: %d", effect.InvocationCount())
	}
	snapshot := journal.CloneSnapshot()
	if snapshot.RetryAuthorizations[retry.RetryAuthorizationID].Consumed {
		t.Fatal("stale coordinator consumed retry authorization")
	}
	identity8 := identity
	identity8.FencingGeneration = 8
	newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: NewFakeMonotonicCounter(11), Effect: effect}
	if _, err := newOwner.Execute(identity8); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("new owner consumed old retry authorization: err=%v", err)
	}
	if effect.InvocationCount() != 1 || journal.CloneSnapshot().RetryAuthorizations[retry.RetryAuthorizationID].Consumed {
		t.Fatal("old-owner retry authorization was consumed")
	}
}

func TestP0DConcurrentRetryConsumesAuthorizationOnce(t *testing.T) {
	c, journal, counter, effect, identity := ambiguousExecutionSetup(t)
	retry, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1))
	if err != nil {
		t.Fatal(err)
	}
	effect.SetFault(FaultEffectSucceeded)
	c1 := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: effect}
	c2 := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: effect}
	start := make(chan struct{})
	type result struct {
		record Record
		err    error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, coordinator := range []*RecoveryCoordinator{c1, c2} {
		wg.Add(1)
		go func(coord *RecoveryCoordinator) {
			defer wg.Done()
			<-start
			record, err := coord.Execute(identity)
			results <- result{record: record, err: err}
		}(coordinator)
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	failures := 0
	for res := range results {
		if res.err == nil {
			successes++
			if res.record.State != StateCompletionDurable || res.record.ExecutionAttempt != 2 {
				t.Fatalf("unexpected winner: %+v", res.record)
			}
		} else {
			failures++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("successes=%d failures=%d want 1/1", successes, failures)
	}
	if effect.InvocationCount() != 2 {
		t.Fatalf("invocation count=%d want=2 total (initial+retry)", effect.InvocationCount())
	}
	snapshot := journal.CloneSnapshot()
	retryAuth := snapshot.RetryAuthorizations[retry.RetryAuthorizationID]
	if !retryAuth.Consumed || retryAuth.ConsumedByExecutionAuthorizationID == "" {
		t.Fatalf("retry not consumed exactly once: %+v", retryAuth)
	}
	attempt2 := 0
	for _, record := range snapshot.History {
		if record.State == StateEffectStarted && record.ExecutionAttempt == 2 {
			attempt2++
		}
	}
	if attempt2 != 1 {
		t.Fatalf("attempt2 EFFECT_STARTED count=%d want=1", attempt2)
	}
	_ = c
}

func TestP0DRetryConsumptionAtomicWithFailedAdmission(t *testing.T) {
	c, journal, _, effect, identity := ambiguousExecutionSetup(t)
	retry, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1))
	if err != nil {
		t.Fatal(err)
	}
	journal.mu.Lock()
	journal.highest = ^uint64(0)
	journal.mu.Unlock()
	effect.SetFault(FaultEffectSucceeded)
	if _, err := c.Execute(identity); !errors.Is(err, ErrSequenceExhausted) {
		t.Fatalf("execute with exhausted sequence err=%v", err)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("failed admission invoked effect: %d", effect.InvocationCount())
	}
	snapshot := journal.CloneSnapshot()
	retryAuth := snapshot.RetryAuthorizations[retry.RetryAuthorizationID]
	if retryAuth.Consumed || retryAuth.ConsumedByExecutionAuthorizationID != "" || retryAuth.ConsumedJournalSequence != 0 {
		t.Fatalf("failed admission consumed retry authorization: %+v", retryAuth)
	}
	view, _, _ := journal.Lookup(identity.OperationID)
	if view.Latest.State != StateAbsenceProven || view.RetryAuthorizationConsumed {
		t.Fatalf("failed admission changed retry state: %+v", view)
	}
	for id, auth := range snapshot.ExecutionAuthorizations {
		if auth.ExecutionAttempt != 1 || !auth.Consumed {
			t.Fatalf("failed admission leaked execution authorization %s: %+v", id, auth)
		}
	}
}
