package protocol

import (
	"errors"
	"fmt"
	"testing"
)

func TestP0BCounterTransitionTable(t *testing.T) {
	states := []CounterRequestState{
		CounterRequestCreated,
		CounterAdvancementRequested,
		CounterAdvancementConfirmed,
		CounterAdvancementLostAck,
		CounterAdvancementFailed,
		CounterResetDetected,
		CounterReconciliationRequired,
	}
	allowed := map[CounterRequestState]map[CounterRequestState]bool{
		CounterRequestCreated: {
			CounterAdvancementRequested:   true,
			CounterAdvancementFailed:      true,
			CounterResetDetected:          true,
			CounterReconciliationRequired: true,
		},
		CounterAdvancementRequested: {
			CounterAdvancementConfirmed:   true,
			CounterAdvancementLostAck:     true,
			CounterAdvancementFailed:      true,
			CounterResetDetected:          true,
			CounterReconciliationRequired: true,
		},
		CounterAdvancementLostAck: {
			CounterAdvancementConfirmed:   true,
			CounterAdvancementFailed:      true,
			CounterResetDetected:          true,
			CounterReconciliationRequired: true,
		},
		CounterReconciliationRequired: {
			CounterAdvancementConfirmed: true,
			CounterAdvancementFailed:    true,
			CounterResetDetected:        true,
		},
		CounterAdvancementConfirmed: {},
		CounterAdvancementFailed:    {},
		CounterResetDetected:        {},
	}
	for _, from := range states {
		for _, to := range states {
			want := allowed[from][to]
			got := CanTransitionCounterRequest(from, to)
			if got != want {
				t.Fatalf("CanTransitionCounterRequest(%s, %s)=%v want=%v", from, to, got, want)
			}
			err := ValidateCounterRequestTransition(from, to)
			if want && err != nil {
				t.Fatalf("valid transition %s -> %s rejected: %v", from, to, err)
			}
			if !want && !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("invalid transition %s -> %s err=%v", from, to, err)
			}
		}
	}
	if CanTransitionCounterRequest("UNKNOWN", CounterAdvancementConfirmed) || CanTransitionCounterRequest(CounterRequestCreated, "UNKNOWN") {
		t.Fatal("unknown counter state accepted")
	}
	if !errors.Is(ValidateCounterRequestTransition("UNKNOWN", CounterAdvancementConfirmed), ErrInvalidTransition) {
		t.Fatal("unknown source state accepted")
	}
	terminal := []CounterRequestState{CounterAdvancementConfirmed, CounterAdvancementFailed, CounterResetDetected}
	for _, s := range terminal {
		if CounterRequestUnresolved(s) {
			t.Fatalf("terminal state %s reported unresolved", s)
		}
		for _, to := range states {
			if CanTransitionCounterRequest(s, to) {
				t.Fatalf("terminal state %s transitioned to %s", s, to)
			}
		}
	}
	unresolved := []CounterRequestState{CounterRequestCreated, CounterAdvancementRequested, CounterAdvancementLostAck, CounterReconciliationRequired}
	for _, s := range unresolved {
		if !CounterRequestUnresolved(s) {
			t.Fatalf("unresolved state %s reported resolved", s)
		}
	}
}

func validCounterRequest(identity OperationIdentity, expected uint64) CounterRequest {
	requested := expected + 1
	id := fmt.Sprintf("counter-%s-%d", identity.OperationID, requested)
	return CounterRequest{
		CounterRequestID:    id,
		AttemptID:           identity.AttemptID,
		ProtocolEpoch:       identity.ProtocolEpoch,
		OperationID:         identity.OperationID,
		ExternalEffectID:    identity.ExternalEffectID,
		EffectFingerprint:   identity.EffectFingerprint,
		ExpectedGeneration:  expected,
		RequestedGeneration: requested,
		Owner:               "recovery-1",
		RecoveryGeneration:  1,
		FencingGeneration:   identity.FencingGeneration,
		State:               CounterRequestCreated,
		RequestDigest:       counterRequestDigestValue(identity, expected, requested),
	}
}

func TestP0BCounterRequestMutationBindingValidation(t *testing.T) {
	journal, identity, _ := newIntentOperation(t)
	req := validCounterRequest(identity, 10)
	created, err := journal.RecordCounterRequest(req)
	if err != nil || created.State != CounterRequestCreated {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	duplicate, err := journal.RecordCounterRequest(req)
	if !errors.Is(err, ErrDuplicateRecord) || duplicate != created {
		t.Fatalf("duplicate=%+v err=%v", duplicate, err)
	}
	conflicting := req
	conflicting.RequestDigest = "other-digest"
	if _, err := journal.RecordCounterRequest(conflicting); !errors.Is(err, ErrCounterRequestConflict) {
		t.Fatalf("conflicting record err=%v", err)
	}
	mutators := []struct {
		name   string
		mutate func(*CounterRequest)
	}{
		{"attempt", func(r *CounterRequest) { r.AttemptID = "attempt-other" }},
		{"epoch", func(r *CounterRequest) { r.ProtocolEpoch++ }},
		{"operation", func(r *CounterRequest) { r.OperationID = "op-other" }},
		{"effect", func(r *CounterRequest) { r.ExternalEffectID = "effect-other" }},
		{"fingerprint", func(r *CounterRequest) { r.EffectFingerprint = "fingerprint-other" }},
		{"expected", func(r *CounterRequest) { r.ExpectedGeneration++ }},
		{"requested", func(r *CounterRequest) { r.RequestedGeneration++ }},
		{"digest", func(r *CounterRequest) { r.RequestDigest = "digest-other" }},
		{"owner", func(r *CounterRequest) { r.Owner = "recovery-other" }},
		{"recovery-generation", func(r *CounterRequest) { r.RecoveryGeneration++ }},
		{"fencing", func(r *CounterRequest) { r.FencingGeneration++ }},
	}
	for _, tc := range mutators {
		t.Run(tc.name, func(t *testing.T) {
			changed := created
			changed.State = CounterAdvancementRequested
			tc.mutate(&changed)
			if _, err := journal.UpdateCounterRequest(changed); !errors.Is(err, ErrCounterRequestConflict) {
				t.Fatalf("binding mutation accepted: %v", err)
			}
			snapshot := journal.CloneSnapshot()
			if snapshot.CounterRequests[created.CounterRequestID] != created {
				t.Fatalf("rejected mutation changed stored request: %+v", snapshot.CounterRequests[created.CounterRequestID])
			}
		})
	}

	// Created cannot skip directly to confirmed.
	skipped := created
	skipped.State = CounterAdvancementConfirmed
	if _, err := journal.UpdateCounterRequest(skipped); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Created -> Confirmed err=%v", err)
	}
	// Unknown state rejected.
	unknown := created
	unknown.State = "UNKNOWN"
	if _, err := journal.UpdateCounterRequest(unknown); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("unknown state err=%v", err)
	}
	// Valid sequence through reconciliation to terminal confirmation.
	requested := created
	requested.State = CounterAdvancementRequested
	requested, err = journal.UpdateCounterRequest(requested)
	if err != nil {
		t.Fatal(err)
	}
	requested.State = CounterAdvancementLostAck
	requested.ObservedGeneration = requested.RequestedGeneration
	requested, err = journal.UpdateCounterRequest(requested)
	if err != nil {
		t.Fatal(err)
	}
	requested.State = CounterReconciliationRequired
	requested, err = journal.UpdateCounterRequest(requested)
	if err != nil {
		t.Fatal(err)
	}
	// Reconciliation cannot return to requested/lost-ack or self-transition.
	for _, to := range []CounterRequestState{CounterAdvancementRequested, CounterAdvancementLostAck, CounterReconciliationRequired} {
		bad := requested
		bad.State = to
		if _, err := journal.UpdateCounterRequest(bad); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("Reconciliation -> %s err=%v", to, err)
		}
	}
	confirmed := requested
	confirmed.State = CounterAdvancementConfirmed
	confirmed, err = journal.UpdateCounterRequest(confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if !confirmed.StateIsTerminalForTest() {
		t.Fatal("confirmed request not terminal")
	}
	// Terminal state cannot be changed again.
	for _, to := range []CounterRequestState{CounterRequestCreated, CounterAdvancementRequested, CounterAdvancementFailed, CounterResetDetected, CounterReconciliationRequired} {
		bad := confirmed
		bad.State = to
		if _, err := journal.UpdateCounterRequest(bad); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("Confirmed -> %s err=%v", to, err)
		}
	}
	if view, ok, err := journal.Lookup(identity.OperationID); err != nil || !ok || view.OutstandingCounterRequest {
		t.Fatalf("confirmed request still outstanding: view=%+v err=%v", view, err)
	}
	// Second request while none is outstanding is allowed.
	second := validCounterRequest(identity, confirmed.RequestedGeneration)
	second.CounterRequestID = fmt.Sprintf("counter-%s-%d", identity.OperationID, second.RequestedGeneration+1)
	second.RequestDigest = counterRequestDigestValue(identity, second.ExpectedGeneration, second.RequestedGeneration)
	if _, err := journal.RecordCounterRequest(second); err != nil {
		t.Fatalf("second request after terminal resolution rejected: %v", err)
	}
}

func (r CounterRequest) StateIsTerminalForTest() bool {
	return !CounterRequestUnresolved(r.State)
}

func TestP0BUnresolvedRequestBlocksSecondAdvanceAndReconcilesFailure(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	if _, err := c.AdvanceIntent(identity); err != nil {
		t.Fatal(err)
	}
	journal.SetFailureBoundary(FailureAfterCounterRequested)
	record, err := c.AdvanceCounter(identity, 10)
	if !errors.Is(err, ErrJournalCorrupt) || record.State != StateTPMAdvancementRequested {
		t.Fatalf("failure boundary record=%+v err=%v", record, err)
	}
	if counter.AdvanceCalls() != 0 || len(journal.CloneSnapshot().CounterRequests) != 1 {
		t.Fatalf("unexpected counter mutation after requested boundary: calls=%d requests=%d", counter.AdvanceCalls(), len(journal.CloneSnapshot().CounterRequests))
	}
	request := journal.CloneSnapshot().CounterRequests[fmt.Sprintf("counter-%s-11", identity.OperationID)]
	if request.State != CounterAdvancementRequested || request.ObservedGeneration != 0 {
		t.Fatalf("request after boundary=%+v", request)
	}
	before := journal.CloneSnapshot()
	if _, err := c.AdvanceCounter(identity, 10); !errors.Is(err, ErrCounterRequestUnresolved) {
		t.Fatalf("second advance while unresolved err=%v", err)
	}
	after := journal.CloneSnapshot()
	if len(after.History) != len(before.History) || len(after.CounterRequests) != 1 {
		t.Fatalf("rejected second advance mutated journal: history %d->%d requests %d->%d", len(before.History), len(after.History), len(before.CounterRequests), len(after.CounterRequests))
	}
	if counter.AdvanceCalls() != 0 || effect.InvocationCount() != 0 {
		t.Fatalf("rejected second advance invoked counter/effect: %d/%d", counter.AdvanceCalls(), effect.InvocationCount())
	}
	// Explicit reconciliation observes the counter was never advanced; the
	// request is terminally failed and the operation is quarantined.
	reconciled, err := c.ReconcileCounter(identity)
	if !errors.Is(err, ErrCounterUnavailable) || reconciled.State != StateQuarantined {
		t.Fatalf("reconcile record=%+v err=%v", reconciled, err)
	}
	snapshot := journal.CloneSnapshot()
	final := snapshot.CounterRequests[request.CounterRequestID]
	if final.State != CounterAdvancementFailed || final.ObservedGeneration != 10 {
		t.Fatalf("failed reconciliation request=%+v", final)
	}
	if counter.AdvanceCalls() != 0 {
		t.Fatalf("reconciliation advanced counter: calls=%d", counter.AdvanceCalls())
	}
	// Terminal request cannot be revived.
	revive := final
	revive.State = CounterAdvancementConfirmed
	if _, err := journal.UpdateCounterRequest(revive); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("terminal request revived: %v", err)
	}
	// Terminal operation cannot execute or advance again.
	if _, err := c.Execute(identity); err == nil {
		t.Fatal("quarantined operation executed")
	}
	if _, err := c.AdvanceCounter(identity, 10); err == nil {
		t.Fatal("quarantined operation advanced counter")
	}
}

func TestP0BLostAckReconcilesExactlyOnceAndBlocksSecondAdvance(t *testing.T) {
	// Use a fresh operation to exercise lost-ack from the intent stage.
	journal2 := NewInMemoryJournal()
	counter2 := NewFakeMonotonicCounter(20)
	effect2 := NewFakeEffectExecutor()
	c2 := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal2, Counter: counter2, Effect: effect2}
	id2 := testIdentity()
	id2.OperationID = "op-lost-ack"
	if _, err := c2.Prepare(id2); err != nil {
		t.Fatal(err)
	}
	if _, err := c2.AdvanceIntent(id2); err != nil {
		t.Fatal(err)
	}
	counter2.SetFault(CounterLostAck)
	record, err := c2.AdvanceCounter(id2, 20)
	if record.State != StateReconciliationRequired || err == nil {
		t.Fatalf("lost ack record=%+v err=%v", record, err)
	}
	if counter2.AdvanceCalls() != 1 {
		t.Fatalf("advance calls=%d want=1", counter2.AdvanceCalls())
	}
	snapshot := journal2.CloneSnapshot()
	requestID := fmt.Sprintf("counter-%s-21", id2.OperationID)
	request := snapshot.CounterRequests[requestID]
	if request.State != CounterAdvancementLostAck || request.ObservedGeneration != 21 {
		t.Fatalf("lost-ack request=%+v", request)
	}
	if _, err := c2.AdvanceCounter(id2, 20); !errors.Is(err, ErrCounterRequestUnresolved) {
		t.Fatalf("lost-ack second advance err=%v", err)
	}
	if counter2.AdvanceCalls() != 1 {
		t.Fatalf("lost-ack second advance called counter: calls=%d", counter2.AdvanceCalls())
	}
	// Readback unavailable transitions to reconciliation required without
	// issuing a confirmation and without changing the counter.
	counter2.SetFault(CounterUnavailableReadback)
	rec, err := c2.ReconcileCounter(id2)
	if !errors.Is(err, ErrCounterUnavailable) || rec.State != StateReconciliationRequired {
		t.Fatalf("unavailable reconcile record=%+v err=%v", rec, err)
	}
	snapshot = journal2.CloneSnapshot()
	request = snapshot.CounterRequests[requestID]
	if request.State != CounterReconciliationRequired {
		t.Fatalf("request after unavailable readback=%+v", request)
	}
	confirmedCount := 0
	for _, r := range snapshot.History {
		if r.State == StateTPMAdvancementConfirmed {
			confirmedCount++
		}
	}
	if confirmedCount != 0 {
		t.Fatalf("unavailable reconcile confirmed counter %d times", confirmedCount)
	}
	// Once readable again, explicit reconciliation confirms from the observed
	// generation and is idempotent.
	counter2.SetFault(CounterSuccess)
	confirmed, err := c2.ReconcileCounter(id2)
	if err != nil || confirmed.State != StateTPMAdvancementConfirmed || confirmed.CounterGeneration != 21 {
		t.Fatalf("confirmed=%+v err=%v", confirmed, err)
	}
	snapshot = journal2.CloneSnapshot()
	request = snapshot.CounterRequests[requestID]
	if request.State != CounterAdvancementConfirmed || request.ObservedGeneration != 21 {
		t.Fatalf("confirmed request=%+v", request)
	}
	again, err := c2.ReconcileCounter(id2)
	if err != nil || again != confirmed {
		t.Fatalf("idempotent reconcile=%+v err=%v want=%+v", again, err, confirmed)
	}
	snapshot = journal2.CloneSnapshot()
	confirmedCount = 0
	for _, r := range snapshot.History {
		if r.State == StateTPMAdvancementConfirmed {
			confirmedCount++
		}
	}
	if confirmedCount != 1 {
		t.Fatalf("confirmed transition count=%d want=1", confirmedCount)
	}
	if counter2.AdvanceCalls() != 1 {
		t.Fatalf("reconciliation re-advanced counter: calls=%d", counter2.AdvanceCalls())
	}
}

func TestP0BCounterFaultClassifications(t *testing.T) {
	t.Run("fail before increment fails and quarantines", func(t *testing.T) {
		c, journal, counter, _, identity := prepared(t)
		if _, err := c.AdvanceIntent(identity); err != nil {
			t.Fatal(err)
		}
		counter.SetFault(CounterFailBeforeIncrement)
		record, err := c.AdvanceCounter(identity, 10)
		if !errors.Is(err, ErrCounterUnavailable) || record.State != StateQuarantined {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		if counter.AdvanceCalls() != 0 {
			t.Fatalf("fail-before counted an advance: %d", counter.AdvanceCalls())
		}
		request := journal.CloneSnapshot().CounterRequests[fmt.Sprintf("counter-%s-11", identity.OperationID)]
		if request.State != CounterAdvancementFailed {
			t.Fatalf("fail-before request=%+v", request)
		}
	})

	t.Run("reset detection quarantines and marks terminal reset", func(t *testing.T) {
		c, journal, counter, _, identity := prepared(t)
		if _, err := c.AdvanceIntent(identity); err != nil {
			t.Fatal(err)
		}
		counter.SetFault(CounterReset)
		record, err := c.AdvanceCounter(identity, 10)
		if !errors.Is(err, ErrResetDetected) || record.State != StateQuarantined {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		request := journal.CloneSnapshot().CounterRequests[fmt.Sprintf("counter-%s-11", identity.OperationID)]
		if request.State != CounterResetDetected {
			t.Fatalf("reset request=%+v", request)
		}
	})

	t.Run("unavailable readback requires reconciliation", func(t *testing.T) {
		c, journal, counter, _, identity := prepared(t)
		if _, err := c.AdvanceIntent(identity); err != nil {
			t.Fatal(err)
		}
		counter.SetFault(CounterUnavailableReadback)
		record, err := c.AdvanceCounter(identity, 10)
		if !errors.Is(err, ErrCounterUnavailable) || record.State != StateReconciliationRequired {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		request := journal.CloneSnapshot().CounterRequests[fmt.Sprintf("counter-%s-11", identity.OperationID)]
		if request.State != CounterReconciliationRequired {
			t.Fatalf("unavailable request=%+v", request)
		}
		if counter.AdvanceCalls() != 0 {
			t.Fatalf("unavailable readback advanced counter: %d", counter.AdvanceCalls())
		}
	})

	t.Run("unexpected generation quarantines as reset", func(t *testing.T) {
		c, journal, counter, _, identity := prepared(t)
		if _, err := c.AdvanceIntent(identity); err != nil {
			t.Fatal(err)
		}
		counter.SetFault(CounterUnexpectedGeneration)
		record, err := c.AdvanceCounter(identity, 10)
		if !errors.Is(err, ErrCounterUnexpected) || record.State != StateQuarantined {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		request := journal.CloneSnapshot().CounterRequests[fmt.Sprintf("counter-%s-11", identity.OperationID)]
		if request.State != CounterResetDetected {
			t.Fatalf("unexpected request=%+v", request)
		}
	})

	t.Run("counter generation regression detected before advance", func(t *testing.T) {
		journal, identity, _ := newIntentOperation(t)
		counter := NewFakeMonotonicCounter(9) // journal has confirmed generation 11 below
		coordinator := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: NewFakeEffectExecutor()}
		if _, err := coordinator.AdvanceIntent(identity); err != nil {
			t.Fatal(err)
		}
		// Directly seed a conflicting journal counter generation for the test.
		journal.mu.Lock()
		view := journal.operations[identity.OperationID]
		view.CounterGeneration = 10
		journal.mu.Unlock()
		record, err := coordinator.AdvanceCounter(identity, 10)
		// Fake counter read returns 9 (regression) and is classified as reset.
		if record.State != StateQuarantined || err == nil {
			t.Fatalf("record=%+v err=%v", record, err)
		}
	})
}

func TestP0BCounterConfirmationRequiresObservedRequestedGeneration(t *testing.T) {
	c, journal, counter, _, identity := prepared(t)
	if _, err := c.AdvanceIntent(identity); err != nil {
		t.Fatal(err)
	}
	journal.SetFailureBoundary(FailureAfterCounterRequested)
	if _, err := c.AdvanceCounter(identity, 10); !errors.Is(err, ErrJournalCorrupt) {
		t.Fatalf("boundary err=%v", err)
	}
	requestID := fmt.Sprintf("counter-%s-11", identity.OperationID)
	forged := Record{
		Identity:           identity.Copy(),
		TransitionType:     TransitionCounterAdvancementConfirmed,
		State:              StateTPMAdvancementConfirmed,
		ExecutionAttempt:   1,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  identity.FencingGeneration,
		CounterGeneration:  11,
		CounterRequestID:   requestID,
		EvidenceID:         requestID,
		EvidenceDigest:     counterRequestDigestValue(identity, 10, 11),
		EvidenceAssurance:  AssuranceModelOnly,
	}
	if _, err := journal.AppendTransition(forged); err == nil {
		t.Fatal("forged counter confirmation accepted without observed generation")
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if view.CounterGeneration != 0 || view.Latest.State != StateTPMAdvancementRequested {
		t.Fatalf("forged confirmation mutated view: %+v", view)
	}
	if counter.AdvanceCalls() != 0 {
		t.Fatalf("forged confirmation advanced counter: %d", counter.AdvanceCalls())
	}
}

func TestP0BMissingCounterDuringReconciliationFailsClosed(t *testing.T) {
	c, journal, counter, _, identity := prepared(t)
	if _, err := c.AdvanceIntent(identity); err != nil {
		t.Fatal(err)
	}
	journal.SetFailureBoundary(FailureAfterCounterRequested)
	if _, err := c.AdvanceCounter(identity, 10); !errors.Is(err, ErrJournalCorrupt) {
		t.Fatalf("boundary err=%v", err)
	}
	requestID := fmt.Sprintf("counter-%s-11", identity.OperationID)
	rec, err := (&RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: nil, Effect: NewFakeEffectExecutor()}).Recover(identity)
	if !errors.Is(err, ErrCounterUnavailable) || rec.State != StateReconciliationRequired {
		t.Fatalf("missing counter recovery record=%+v err=%v", rec, err)
	}
	request := journal.CloneSnapshot().CounterRequests[requestID]
	if request.State != CounterReconciliationRequired {
		t.Fatalf("missing counter request=%+v", request)
	}
	if counter.AdvanceCalls() != 0 {
		t.Fatalf("missing counter advanced: %d", counter.AdvanceCalls())
	}
	// Explicit reconciliation with a readable counter then resolves the
	// unresolved request as not advanced and quarantines.
	rec, err = c.ReconcileCounter(identity)
	if !errors.Is(err, ErrCounterUnavailable) || rec.State != StateQuarantined {
		t.Fatalf("readable reconciliation record=%+v err=%v", rec, err)
	}
	request = journal.CloneSnapshot().CounterRequests[requestID]
	if request.State != CounterAdvancementFailed {
		t.Fatalf("final request=%+v", request)
	}
}
