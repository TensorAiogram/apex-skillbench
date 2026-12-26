package protocol

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func assertHistoryIdentity(t *testing.T, history []Record, identity OperationIdentity) {
	t.Helper()
	for i, record := range history {
		base := record.Identity.Copy()
		base.FencingGeneration = 0
		want := identity.Copy()
		want.FencingGeneration = 0
		if base != want {
			t.Fatalf("history[%d] identity changed: %+v want base %+v", i, record.Identity, identity)
		}
		if record.FencingGeneration != record.Identity.FencingGeneration {
			t.Fatalf("history[%d] fencing mismatch: record=%d identity=%d", i, record.FencingGeneration, record.Identity.FencingGeneration)
		}
	}
}

func countState(history []Record, state State) int {
	count := 0
	for _, record := range history {
		if record.State == state {
			count++
		}
	}
	return count
}

func TestP0EFailureBoundariesPreserveMultiStepState(t *testing.T) {
	t.Run("after execution admission leaves pending ledger and recovers to unknown", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceeded)
		journal.SetFailureBoundary(FailureAfterExecutionAdmission)
		record, err := c.Execute(identity)
		if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectStarted {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		if effect.InvocationCount() != 0 {
			t.Fatalf("admission boundary invoked effect: %d", effect.InvocationCount())
		}
		snapshot := journal.CloneSnapshot()
		ledger := snapshot.EffectLedger[identity.ExternalEffectID]
		if ledger.Status != EffectPending || ledger.InvocationStarted || ledger.EffectObserved || ledger.Committed || ledger.ExecutionCount != 0 || ledger.ActualAttempt != 0 || ledger.AuthorizedAttempt != 1 {
			t.Fatalf("pending ledger not preserved: %+v", ledger)
		}
		auth := snapshot.ExecutionAuthorizations[ledger.AuthorizationID]
		if auth.AuthorizationID == "" || auth.Consumed || auth.InvocationStarted {
			t.Fatalf("admission authorization state mismatch: %+v", auth)
		}
		history, _ := journal.History(identity.OperationID)
		assertHistoryIdentity(t, history, identity)

		recovered, err := c.Recover(identity)
		if !errors.Is(err, ErrEffectAmbiguous) || recovered.State != StateReconciliationRequired {
			t.Fatalf("first recovery record=%+v err=%v", recovered, err)
		}
		view, _, _ := journal.Lookup(identity.OperationID)
		if view.ReconciliationBudget.Current != 1 || len(view.RetryAuthorizations) != 0 || view.RetryAuthorizationID != "" {
			t.Fatalf("missing effect authorized retry or lost budget: %+v", view)
		}
		ledger = journal.CloneSnapshot().EffectLedger[identity.ExternalEffectID]
		if ledger.Status != EffectPending || ledger.InvocationStarted || ledger.Committed || ledger.ExecutionCount != 0 {
			t.Fatalf("missing effect recovery changed pending ledger: %+v", ledger)
		}
		second, err := c.Recover(identity)
		if !errors.Is(err, ErrEffectAmbiguous) || second.State != StateReconciliationRequired {
			t.Fatalf("second recovery record=%+v err=%v", second, err)
		}
		view, _, _ = journal.Lookup(identity.OperationID)
		if view.ReconciliationBudget.Current != 2 {
			t.Fatalf("budget after second recovery=%d want 2", view.ReconciliationBudget.Current)
		}
		third, err := c.Recover(identity)
		if !errors.Is(err, ErrEffectAmbiguous) || third.State != StateQuarantined {
			t.Fatalf("third recovery record=%+v err=%v", third, err)
		}
		view, _, _ = journal.Lookup(identity.OperationID)
		if view.ReconciliationBudget.Current != 3 || view.Latest.State != StateQuarantined {
			t.Fatalf("budget exhaustion view=%+v", view)
		}
		again, err := c.Recover(identity)
		if err != nil || again != third {
			t.Fatalf("terminal recovery not idempotent: again=%+v err=%v want=%+v", again, err, third)
		}
		if effect.InvocationCount() != 0 {
			t.Fatalf("missing effect recovery invoked effect: %d", effect.InvocationCount())
		}
	})

	t.Run("after effect invocation preserves invocation and recovery finalizes without replay", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceeded)
		journal.SetFailureBoundary(FailureAfterEffectInvocation)
		record, err := c.Execute(identity)
		if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectStarted {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		if effect.InvocationCount() != 1 {
			t.Fatalf("invocation count=%d want 1", effect.InvocationCount())
		}
		snapshot := journal.CloneSnapshot()
		ledger := snapshot.EffectLedger[identity.ExternalEffectID]
		if ledger.Status != EffectSucceeded || !ledger.InvocationStarted || ledger.EffectObserved || ledger.Committed || ledger.ExecutionCount != 1 || ledger.ActualAttempt != 1 || ledger.AuthorizedAttempt != 1 {
			t.Fatalf("invocation ledger mismatch: %+v", ledger)
		}
		auth := snapshot.ExecutionAuthorizations[ledger.AuthorizationID]
		if !auth.Consumed || !auth.InvocationStarted {
			t.Fatalf("authorization consumption not preserved: %+v", auth)
		}

		recovered, err := c.Recover(identity)
		if err != nil || recovered.State != StateCompletionDurable || recovered.ExecutionAttempt != 1 || recovered.ExecutionCount != 1 {
			t.Fatalf("recovered=%+v err=%v", recovered, err)
		}
		if effect.InvocationCount() != 1 {
			t.Fatalf("recovery re-invoked effect: %d", effect.InvocationCount())
		}
		snapshot = journal.CloneSnapshot()
		ledger = snapshot.EffectLedger[identity.ExternalEffectID]
		if ledger.Status != EffectSucceeded || !ledger.EffectObserved || !ledger.Committed || ledger.ExecutionCount != 1 || ledger.AuthorizationID != auth.AuthorizationID || ledger.Evidence.ObservationType != ObservationEffectPresent {
			t.Fatalf("recovered ledger mismatch: %+v", ledger)
		}
		history, _ := journal.History(identity.OperationID)
		assertHistoryIdentity(t, history, identity)
		if countState(history, StateEffectStarted) != 1 || countState(history, StateEffectObserved) != 1 || countState(history, StateCompletionDurable) != 1 {
			t.Fatalf("completion history counts: started=%d observed=%d complete=%d", countState(history, StateEffectStarted), countState(history, StateEffectObserved), countState(history, StateCompletionDurable))
		}
		before := len(history)
		again, err := c.Recover(identity)
		if err != nil || again != recovered {
			t.Fatalf("terminal recovery=%+v err=%v want=%+v", again, err, recovered)
		}
		historyAfter, _ := journal.History(identity.OperationID)
		if len(historyAfter) != before {
			t.Fatalf("terminal recovery appended history: %d -> %d", before, len(historyAfter))
		}
	})

	t.Run("after effect observed recovery completes without effect access", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceeded)
		journal.SetFailureBoundary(FailureAfterEffectObserved)
		record, err := c.Execute(identity)
		if !errors.Is(err, ErrJournalCorrupt) || record.State != StateEffectObserved {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		if effect.InvocationCount() != 1 {
			t.Fatalf("invocation count=%d want 1", effect.InvocationCount())
		}
		snapshot := journal.CloneSnapshot()
		ledger := snapshot.EffectLedger[identity.ExternalEffectID]
		if ledger.Status != EffectSucceeded || !ledger.InvocationStarted || !ledger.EffectObserved || ledger.Committed || ledger.ExecutionCount != 1 {
			t.Fatalf("observed ledger mismatch before recovery: %+v", ledger)
		}

		// Passing a nil effect proves the observed-completion path does not
		// depend on re-observing or re-invoking the executor.
		recoveryOnly := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: nil}
		recovered, err := recoveryOnly.Recover(identity)
		if err != nil || recovered.State != StateCompletionDurable || recovered.ExecutionAttempt != 1 || recovered.ExecutionCount != 1 {
			t.Fatalf("recovered=%+v err=%v", recovered, err)
		}
		if effect.InvocationCount() != 1 {
			t.Fatalf("completion recovery invoked effect: %d", effect.InvocationCount())
		}
		snapshot = journal.CloneSnapshot()
		ledger = snapshot.EffectLedger[identity.ExternalEffectID]
		if !ledger.Committed || !ledger.EffectObserved || ledger.Status != EffectSucceeded || ledger.ExecutionCount != 1 {
			t.Fatalf("recovered ledger mismatch: %+v", ledger)
		}
		history, _ := journal.History(identity.OperationID)
		assertHistoryIdentity(t, history, identity)
		if countState(history, StateEffectObserved) != 1 || countState(history, StateCompletionDurable) != 1 || countState(history, StateEffectStarted) != 1 {
			t.Fatalf("unexpected history states: %+v", history)
		}
		// A second recovery must not duplicate completion.
		again, err := recoveryOnly.Recover(identity)
		if err != nil || again != recovered {
			t.Fatalf("second recovery=%+v err=%v", again, err)
		}
	})

	t.Run("after counter requested recovery reconciles failure without second advance", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		if _, err := c.AdvanceIntent(identity); err != nil {
			t.Fatal(err)
		}
		journal.SetFailureBoundary(FailureAfterCounterRequested)
		record, err := c.AdvanceCounter(identity, 10)
		if !errors.Is(err, ErrJournalCorrupt) || record.State != StateTPMAdvancementRequested {
			t.Fatalf("record=%+v err=%v", record, err)
		}
		if counter.AdvanceCalls() != 0 || counter.ReadValue() != 10 {
			t.Fatalf("requested boundary advanced counter: calls=%d generation=%d", counter.AdvanceCalls(), counter.ReadValue())
		}
		requestID := "counter-" + identity.OperationID + "-11"
		request := journal.CloneSnapshot().CounterRequests[requestID]
		if request.State != CounterAdvancementRequested || request.ObservedGeneration != 0 {
			t.Fatalf("request after boundary=%+v", request)
		}

		recovered, err := c.Recover(identity)
		if !errors.Is(err, ErrCounterUnavailable) || recovered.State != StateQuarantined {
			t.Fatalf("recovered=%+v err=%v", recovered, err)
		}
		if counter.AdvanceCalls() != 0 || counter.ReadValue() != 10 || effect.InvocationCount() != 0 {
			t.Fatalf("counter recovery mutated counter/effect: calls=%d gen=%d effect=%d", counter.AdvanceCalls(), counter.ReadValue(), effect.InvocationCount())
		}
		snapshot := journal.CloneSnapshot()
		request = snapshot.CounterRequests[requestID]
		if request.State != CounterAdvancementFailed || request.ObservedGeneration != 10 {
			t.Fatalf("failed request=%+v", request)
		}
		history := snapshot.History
		assertHistoryIdentity(t, history, identity)
		if countState(history, StateTPMAdvancementRequested) != 1 || history[len(history)-1].State != StateQuarantined {
			t.Fatalf("unexpected history: %+v", history)
		}
		again, err := c.Recover(identity)
		if err != nil || again != recovered {
			t.Fatalf("terminal recovery=%+v err=%v", again, err)
		}
		if _, err := c.AdvanceCounter(identity, 10); err == nil {
			t.Fatal("quarantined operation advanced counter")
		}
		if _, err := c.Execute(identity); err == nil {
			t.Fatal("quarantined operation executed effect")
		}
	})

	t.Run("rollback detection blocks all mutating recovery paths", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceededAckLost)
		if _, err := c.Execute(identity); !errors.Is(err, ErrEffectAmbiguous) {
			t.Fatalf("setup err=%v", err)
		}
		invocations := effect.InvocationCount()
		if err := journal.RollbackToSequence(1); !errors.Is(err, ErrRollbackDetected) {
			t.Fatalf("rollback err=%v", err)
		}
		if _, err := c.Recover(identity); !errors.Is(err, ErrRollbackDetected) {
			t.Fatalf("recover after rollback err=%v", err)
		}
		if _, err := c.Execute(identity); !errors.Is(err, ErrRollbackDetected) {
			t.Fatalf("execute after rollback err=%v", err)
		}
		if _, err := c.AdvanceCounter(identity, 11); !errors.Is(err, ErrRollbackDetected) {
			t.Fatalf("counter after rollback err=%v", err)
		}
		if _, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1)); !errors.Is(err, ErrRollbackDetected) {
			t.Fatalf("retry after rollback err=%v", err)
		}
		if effect.InvocationCount() != invocations {
			t.Fatalf("rollback recovery invoked effect: %d -> %d", invocations, effect.InvocationCount())
		}
	})
}

func TestP0ERecoverySerializedWithTakeoverAndRejectsStaleOwner(t *testing.T) {
	t.Run("takeover waits for recovery transaction and then sees terminal", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceeded)
		journal.SetFailureBoundary(FailureAfterEffectInvocation)
		if _, err := c.Execute(identity); !errors.Is(err, ErrJournalCorrupt) {
			t.Fatalf("setup err=%v", err)
		}

		observationEntered := make(chan struct{})
		releaseObservation := make(chan struct{})
		var once sync.Once
		journal.setBeforeRecoveryObservationHook(func() {
			once.Do(func() { close(observationEntered) })
			<-releaseObservation
		})
		type recoverResult struct {
			record Record
			err    error
		}
		recoveryDone := make(chan recoverResult, 1)
		go func() {
			record, err := c.Recover(identity)
			recoveryDone <- recoverResult{record: record, err: err}
		}()
		select {
		case <-observationEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("recovery did not reach observation barrier")
		}

		takeoverEntered := make(chan struct{})
		journal.setBeforeTakeoverAdmissionHook(func() { close(takeoverEntered) })
		type takeoverResult struct {
			lease Lease
			err   error
		}
		takeoverDone := make(chan takeoverResult, 1)
		go func() {
			lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
			takeoverDone <- takeoverResult{lease: lease, err: err}
		}()
		select {
		case <-takeoverEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("takeover did not reach admission barrier")
		}
		select {
		case result := <-takeoverDone:
			t.Fatalf("takeover completed while recovery transaction was active: %+v", result)
		default:
		}
		close(releaseObservation)

		var recovery recoverResult
		select {
		case recovery = <-recoveryDone:
		case <-time.After(5 * time.Second):
			t.Fatal("recovery did not complete")
		}
		if recovery.err != nil || recovery.record.State != StateCompletionDurable {
			t.Fatalf("recovery=%+v err=%v", recovery.record, recovery.err)
		}
		var takeover takeoverResult
		select {
		case takeover = <-takeoverDone:
		case <-time.After(5 * time.Second):
			t.Fatal("takeover did not complete after recovery")
		}
		if !errors.Is(takeover.err, ErrQuarantined) {
			t.Fatalf("takeover after terminal recovery err=%v", takeover.err)
		}
		if len(journal.CloneSnapshot().Takeovers) != 0 {
			t.Fatalf("takeover event published after terminal recovery: %+v", journal.CloneSnapshot().Takeovers)
		}
		if effect.InvocationCount() != 1 {
			t.Fatalf("effect invoked during recovery/takeover: %d", effect.InvocationCount())
		}
	})

	t.Run("stale owner cannot recover or mutate reconciliation budget", func(t *testing.T) {
		c, journal, counter, effect, identity := prepared(t)
		advanceToEffect(t, c, identity, counter)
		effect.SetFault(FaultEffectSucceededAckLost)
		if _, err := c.Execute(identity); !errors.Is(err, ErrEffectAmbiguous) {
			t.Fatalf("setup err=%v", err)
		}
		if _, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
			t.Fatal(err)
		}
		before, _ := journal.History(identity.OperationID)
		viewBefore, _, _ := journal.Lookup(identity.OperationID)
		invocations := effect.InvocationCount()
		if _, err := c.Recover(identity); !errors.Is(err, ErrStaleOwner) {
			t.Fatalf("stale recover err=%v", err)
		}
		if _, err := c.Execute(identity); !errors.Is(err, ErrStaleOwner) {
			t.Fatalf("stale execute err=%v", err)
		}
		if _, err := c.AuthorizeRetry(identity, absenceEvidence(identity, 1)); !errors.Is(err, ErrStaleOwner) {
			t.Fatalf("stale retry err=%v", err)
		}
		after, _ := journal.History(identity.OperationID)
		viewAfter, _, _ := journal.Lookup(identity.OperationID)
		if len(after) != len(before) || viewAfter.ReconciliationBudget.Current != viewBefore.ReconciliationBudget.Current || effect.InvocationCount() != invocations {
			t.Fatalf("stale owner mutated journal: history %d->%d budget %d->%d effect %d->%d", len(before), len(after), viewBefore.ReconciliationBudget.Current, viewAfter.ReconciliationBudget.Current, invocations, effect.InvocationCount())
		}
		// New owner can recover the ambiguous effect and advance reconciliation.
		identity8 := identity
		identity8.FencingGeneration = 8
		newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: counter, Effect: effect}
		recovered, err := newOwner.Recover(identity8)
		if !errors.Is(err, ErrEffectAmbiguous) || recovered.State != StateReconciliationRequired {
			t.Fatalf("new owner recovery record=%+v err=%v", recovered, err)
		}
		view, _, _ := journal.Lookup(identity.OperationID)
		if view.ReconciliationBudget.Current != viewBefore.ReconciliationBudget.Current+1 {
			t.Fatalf("new owner did not persist budget: before=%d after=%d", viewBefore.ReconciliationBudget.Current, view.ReconciliationBudget.Current)
		}
	})
}
