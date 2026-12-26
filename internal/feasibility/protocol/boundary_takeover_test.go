package protocol

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

const boundaryTimeout = 5 * time.Second

type boundaryExecutionResult struct {
	record Record
	err    error
}

type boundaryTakeoverResult struct {
	lease Lease
	err   error
}

func waitExecutionResult(t *testing.T, ch <-chan boundaryExecutionResult) boundaryExecutionResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(boundaryTimeout):
		t.Fatal("execution did not complete")
		return boundaryExecutionResult{}
	}
}

func waitTakeoverResult(t *testing.T, ch <-chan boundaryTakeoverResult) boundaryTakeoverResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(boundaryTimeout):
		t.Fatal("takeover did not complete")
		return boundaryTakeoverResult{}
	}
}

func TestBoundaryExecutionBeforeTakeoverAtInvocation(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)

	invocationEntered := make(chan struct{})
	releaseInvocation := make(chan struct{})
	var invocationOnce sync.Once
	journal.setBeforeExecutionInvocationHook(func() {
		invocationOnce.Do(func() { close(invocationEntered) })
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
		t.Fatal("execution did not reach invocation boundary")
	}

	if journal.opMu.TryLock() {
		journal.opMu.Unlock()
		t.Fatal("execution did not hold opMu at invocation boundary")
	}
	before := journal.CloneSnapshot()
	viewBefore, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if viewBefore.Latest.State != StateEffectStarted || viewBefore.Lease.RecoveryOwner != "recovery-1" || viewBefore.FencingGeneration != 7 {
		t.Fatalf("unexpected pre-release view: %+v", viewBefore)
	}
	ledgerBefore := before.EffectLedger[identity.ExternalEffectID]
	if ledgerBefore.Status != EffectPending || ledgerBefore.InvocationStarted || ledgerBefore.ExecutionCount != 0 {
		t.Fatalf("pending ledger not established at invocation boundary: %+v", ledgerBefore)
	}
	authBefore := before.ExecutionAuthorizations[ledgerBefore.AuthorizationID]
	if authBefore.Consumed || authBefore.InvocationStarted {
		t.Fatalf("authorization consumed before invocation: %+v", authBefore)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("effect invoked before boundary release: %d", effect.InvocationCount())
	}

	takeoverAttempted := make(chan struct{})
	releaseTakeoverAdmission := make(chan struct{})
	var takeoverAttemptOnce sync.Once
	journal.setBeforeTakeoverAdmissionHook(func() {
		takeoverAttemptOnce.Do(func() { close(takeoverAttempted) })
		<-releaseTakeoverAdmission
	})
	takeoverDone := make(chan boundaryTakeoverResult, 1)
	go func() {
		lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
		takeoverDone <- boundaryTakeoverResult{lease: lease, err: err}
	}()

	select {
	case <-takeoverAttempted:
	case <-time.After(boundaryTimeout):
		t.Fatal("takeover did not reach admission hook")
	}
	during := journal.CloneSnapshot()
	if len(during.Takeovers) != 0 || len(during.History) != len(before.History) {
		t.Fatalf("takeover published while execution active: history %d->%d takeovers=%d", len(before.History), len(during.History), len(during.Takeovers))
	}
	viewDuring, _, _ := journal.Lookup(identity.OperationID)
	if viewDuring.Lease.RecoveryOwner != "recovery-1" || viewDuring.Lease.RecoveryGeneration != 1 || viewDuring.FencingGeneration != 7 {
		t.Fatalf("takeover mutated ownership before execution release: %+v", viewDuring)
	}
	// Admit the takeover attempt while execution still owns opMu. It can only
	// proceed after the execution transaction releases the operation lock.
	close(releaseTakeoverAdmission)
	close(releaseInvocation)
	execution := waitExecutionResult(t, executionDone)
	if execution.err != nil || execution.record.State != StateCompletionDurable {
		t.Fatalf("execution result=%+v err=%v", execution.record, execution.err)
	}
	takeover := waitTakeoverResult(t, takeoverDone)
	if !errors.Is(takeover.err, ErrQuarantined) {
		t.Fatalf("takeover after terminal completion err=%v want ErrQuarantined", takeover.err)
	}
	if takeover.lease != (Lease{}) {
		t.Fatalf("failed takeover returned lease: %+v", takeover.lease)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("effect invocation count=%d want 1", effect.InvocationCount())
	}
	after := journal.CloneSnapshot()
	if len(after.Takeovers) != 0 {
		t.Fatalf("failed takeover published event: %+v", after.Takeovers)
	}
	viewAfter, _, _ := journal.Lookup(identity.OperationID)
	if viewAfter.Lease.RecoveryOwner != "recovery-1" || viewAfter.Lease.RecoveryGeneration != 1 || viewAfter.FencingGeneration != 7 {
		t.Fatalf("failed takeover changed ownership: %+v", viewAfter)
	}
	ledgerAfter := after.EffectLedger[identity.ExternalEffectID]
	authAfter := after.ExecutionAuthorizations[ledgerAfter.AuthorizationID]
	if ledgerAfter.Status != EffectSucceeded || !ledgerAfter.InvocationStarted || !ledgerAfter.EffectObserved || !ledgerAfter.Committed || ledgerAfter.ActualAttempt != 1 || ledgerAfter.ExecutionCount != 1 || ledgerAfter.AuthorizationID != authBefore.AuthorizationID {
		t.Fatalf("ledger after execution mismatch: %+v", ledgerAfter)
	}
	if !authAfter.Consumed || !authAfter.InvocationStarted || authAfter.AuthorizationID != authBefore.AuthorizationID {
		t.Fatalf("authorization consumption mismatch: %+v", authAfter)
	}
	if viewAfter.Latest.State != StateCompletionDurable || viewAfter.Latest.JournalSequence != viewBefore.Latest.JournalSequence+2 {
		t.Fatalf("final latest record=%+v want two appended execution transitions", viewAfter.Latest)
	}
}

func TestBoundaryTakeoverBeforeExecutionAtAdmission(t *testing.T) {
	// The stale execution is rejected before it can issue an authorization or
	// write ledger state; the new owner then executes exactly once.
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)

	admissionEntered := make(chan struct{})
	releaseAdmission := make(chan struct{})
	var admissionOnce sync.Once
	journal.setBeforeExecutionAdmissionHook(func() {
		admissionOnce.Do(func() { close(admissionEntered) })
		<-releaseAdmission
	})
	executionDone := make(chan boundaryExecutionResult, 1)
	go func() {
		record, err := c.Execute(identity)
		executionDone <- boundaryExecutionResult{record: record, err: err}
	}()
	select {
	case <-admissionEntered:
	case <-time.After(boundaryTimeout):
		t.Fatal("stale execution did not reach admission hook")
	}

	lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
	if err != nil {
		t.Fatalf("takeover err=%v", err)
	}
	if lease != (Lease{RecoveryOwner: "recovery-2", RecoveryGeneration: 2}) {
		t.Fatalf("lease=%+v", lease)
	}
	postTakeover := journal.CloneSnapshot()
	view, _, _ := journal.Lookup(identity.OperationID)
	if view.FencingGeneration != 8 || view.Identity.FencingGeneration != 8 || view.Lease != lease {
		t.Fatalf("takeover binding mismatch: view=%+v", view)
	}
	if len(postTakeover.Takeovers) != 1 || postTakeover.Takeovers[0].NewFencingGeneration != 8 || postTakeover.Takeovers[0].NewRecoveryGeneration != 2 {
		t.Fatalf("takeover event mismatch: %+v", postTakeover.Takeovers)
	}
	if len(postTakeover.EffectLedger) != 0 || len(postTakeover.ExecutionAuthorizations) != 0 {
		t.Fatalf("takeover mutated effect ledger/auth state: ledger=%d auth=%d", len(postTakeover.EffectLedger), len(postTakeover.ExecutionAuthorizations))
	}

	close(releaseAdmission)
	stale := waitExecutionResult(t, executionDone)
	if !errors.Is(stale.err, ErrStaleOwner) {
		t.Fatalf("stale execution err=%v want ErrStaleOwner", stale.err)
	}
	if stale.record != (Record{}) {
		t.Fatalf("stale execution returned record: %+v", stale.record)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("stale execution invoked effect: %d", effect.InvocationCount())
	}
	afterStale := journal.CloneSnapshot()
	if len(afterStale.History) != len(postTakeover.History) || len(afterStale.EffectLedger) != 0 || len(afterStale.ExecutionAuthorizations) != 0 || len(afterStale.Takeovers) != 1 {
		t.Fatalf("stale execution mutated journal: history %d->%d ledger=%d auth=%d takeovers=%d", len(postTakeover.History), len(afterStale.History), len(afterStale.EffectLedger), len(afterStale.ExecutionAuthorizations), len(afterStale.Takeovers))
	}

	t.Run("stale pre-takeover authorization invalid", func(t *testing.T) {
		oldJournal, fake, staleAuth, oldIdentity := captureUnconsumedAuthorization(t)
		if _, err := oldJournal.Takeover(oldIdentity.OperationID, "recovery-1", 1, 7, "recovery-2"); err != nil {
			t.Fatal(err)
		}
		if _, err := fake.Execute(staleAuth); !errors.Is(err, ErrStaleOwner) {
			t.Fatalf("stale authorization err=%v want ErrStaleOwner", err)
		}
		if fake.InvocationCount() != 0 {
			t.Fatalf("stale authorization invoked effect %d times", fake.InvocationCount())
		}
	})

	identity8 := identity
	identity8.FencingGeneration = 8
	newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: counter, Effect: effect}
	completed, err := newOwner.Execute(identity8)
	if err != nil || completed.State != StateCompletionDurable || completed.RecoveryOwner != "recovery-2" || completed.RecoveryGeneration != 2 || completed.FencingGeneration != 8 {
		t.Fatalf("new owner execution=%+v err=%v", completed, err)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("new owner invocation count=%d want 1", effect.InvocationCount())
	}
	final := journal.CloneSnapshot()
	ledger := final.EffectLedger[identity.ExternalEffectID]
	if ledger.Status != EffectSucceeded || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed || ledger.ExecutionCount != 1 || ledger.AuthorizedAttempt != 1 || ledger.ActualAttempt != 1 {
		t.Fatalf("new owner ledger=%+v", ledger)
	}
	auth := final.ExecutionAuthorizations[ledger.AuthorizationID]
	if !auth.Consumed || auth.Owner != "recovery-2" || auth.RecoveryGeneration != 2 || auth.FencingGeneration != 8 {
		t.Fatalf("new owner authorization=%+v", auth)
	}
	if len(final.Takeovers) != 1 {
		t.Fatalf("takeover events=%d want 1", len(final.Takeovers))
	}
}

func TestBoundaryRecoverySerializedWithExecutionInvocation(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)

	invocationEntered := make(chan struct{})
	releaseInvocation := make(chan struct{})
	var invocationOnce sync.Once
	journal.setBeforeExecutionInvocationHook(func() {
		invocationOnce.Do(func() { close(invocationEntered) })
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
		t.Fatal("execution did not reach invocation boundary")
	}

	recoveryAttempted := make(chan struct{})
	releaseRecoveryAdmission := make(chan struct{})
	var recoveryOnce sync.Once
	journal.setBeforeRecoveryAdmissionHook(func() {
		recoveryOnce.Do(func() { close(recoveryAttempted) })
		<-releaseRecoveryAdmission
	})
	recoveryDone := make(chan boundaryExecutionResult, 1)
	go func() {
		record, err := c.Recover(identity)
		recoveryDone <- boundaryExecutionResult{record: record, err: err}
	}()
	select {
	case <-recoveryAttempted:
	case <-time.After(boundaryTimeout):
		t.Fatal("recovery did not reach admission hook")
	}
	// prepared, intent, counter requested, counter confirmed, and execution
	// authorization/start are all published before the invocation callback.
	beforeRelease := journal.CloneSnapshot()
	if len(beforeRelease.History) != 6 {
		t.Fatalf("pre-release history length=%d want 6", len(beforeRelease.History))
	}
	if view, _, _ := journal.Lookup(identity.OperationID); view.Latest.State != StateEffectStarted {
		t.Fatalf("state changed while execution active: %+v", view)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("effect invoked before release: %d", effect.InvocationCount())
	}
	if journal.opMu.TryLock() {
		journal.opMu.Unlock()
		t.Fatal("execution did not hold opMu at invocation boundary")
	}
	close(releaseRecoveryAdmission)
	close(releaseInvocation)
	execution := waitExecutionResult(t, executionDone)
	if execution.err != nil || execution.record.State != StateCompletionDurable {
		t.Fatalf("execution=%+v err=%v", execution.record, execution.err)
	}
	recovery := waitExecutionResult(t, recoveryDone)
	if recovery.err != nil || recovery.record != execution.record {
		t.Fatalf("recovery=%+v err=%v want exact terminal record=%+v", recovery.record, recovery.err, execution.record)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("invocation count=%d want 1", effect.InvocationCount())
	}
	final := journal.CloneSnapshot()
	if len(final.History) != len(beforeRelease.History)+2 {
		t.Fatalf("history length=%d want %d", len(final.History), len(beforeRelease.History)+2)
	}
	ledger := final.EffectLedger[identity.ExternalEffectID]
	if ledger.ExecutionCount != 1 || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed {
		t.Fatalf("ledger=%+v", ledger)
	}
	if len(final.ExecutionAuthorizations) != 1 {
		t.Fatalf("authorization count=%d want 1", len(final.ExecutionAuthorizations))
	}
	for id, auth := range final.ExecutionAuthorizations {
		if !auth.Consumed || !auth.InvocationStarted || auth.AuthorizationID != id || auth.AuthorizationID != ledger.AuthorizationID {
			t.Fatalf("authorization=%s %+v", id, auth)
		}
	}
}

func TestBoundaryFailureWhileTakeoverWaits(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterExecutionAdmission)

	failureEntered := make(chan struct{})
	releaseFailure := make(chan struct{})
	var failureOnce sync.Once
	journal.setBeforeExecutionFailureReleaseHook(func() {
		failureOnce.Do(func() { close(failureEntered) })
		<-releaseFailure
	})
	executionDone := make(chan boundaryExecutionResult, 1)
	go func() {
		record, err := c.Execute(identity)
		executionDone <- boundaryExecutionResult{record: record, err: err}
	}()
	select {
	case <-failureEntered:
	case <-time.After(boundaryTimeout):
		t.Fatal("execution did not reach injected failure boundary")
	}
	if journal.opMu.TryLock() {
		journal.opMu.Unlock()
		t.Fatal("execution boundary did not hold opMu")
	}
	before := journal.CloneSnapshot()
	viewBefore, _, _ := journal.Lookup(identity.OperationID)
	if viewBefore.Latest.State != StateEffectStarted {
		t.Fatalf("state at failure=%s want EFFECT_STARTED", viewBefore.Latest.State)
	}
	ledgerBefore := before.EffectLedger[identity.ExternalEffectID]
	if ledgerBefore.Status != EffectPending || ledgerBefore.InvocationStarted || ledgerBefore.ActualAttempt != 0 || ledgerBefore.ExecutionCount != 0 {
		t.Fatalf("pending ledger at failure=%+v", ledgerBefore)
	}
	authBefore := before.ExecutionAuthorizations[ledgerBefore.AuthorizationID]
	if authBefore.Consumed || authBefore.InvocationStarted {
		t.Fatalf("authorization consumed at admission failure: %+v", authBefore)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("effect invoked during admission failure: %d", effect.InvocationCount())
	}

	takeoverAttempted := make(chan struct{})
	releaseTakeoverAdmission := make(chan struct{})
	var takeoverOnce sync.Once
	journal.setBeforeTakeoverAdmissionHook(func() {
		takeoverOnce.Do(func() { close(takeoverAttempted) })
		<-releaseTakeoverAdmission
	})
	takeoverDone := make(chan boundaryTakeoverResult, 1)
	go func() {
		lease, err := journal.Takeover(identity.OperationID, "recovery-1", 1, 7, "recovery-2")
		takeoverDone <- boundaryTakeoverResult{lease: lease, err: err}
	}()
	select {
	case <-takeoverAttempted:
	case <-time.After(boundaryTimeout):
		t.Fatal("takeover did not reach admission hook")
	}
	if len(journal.CloneSnapshot().Takeovers) != 0 {
		t.Fatal("takeover published during failure boundary hold")
	}
	if journal.opMu.TryLock() {
		journal.opMu.Unlock()
		t.Fatal("execution failure boundary did not hold opMu")
	}

	close(releaseTakeoverAdmission)
	close(releaseFailure)
	execution := waitExecutionResult(t, executionDone)
	if !errors.Is(execution.err, ErrJournalCorrupt) || execution.record.State != StateEffectStarted {
		t.Fatalf("failure execution=%+v err=%v", execution.record, execution.err)
	}
	takeover := waitTakeoverResult(t, takeoverDone)
	if takeover.err != nil || takeover.lease != (Lease{RecoveryOwner: "recovery-2", RecoveryGeneration: 2}) {
		t.Fatalf("takeover after failure release lease=%+v err=%v", takeover.lease, takeover.err)
	}
	afterTakeover := journal.CloneSnapshot()
	ledgerAfter := afterTakeover.EffectLedger[identity.ExternalEffectID]
	if ledgerAfter != ledgerBefore {
		t.Fatalf("takeover changed pending ledger: before=%+v after=%+v", ledgerBefore, ledgerAfter)
	}
	authAfter := afterTakeover.ExecutionAuthorizations[authBefore.AuthorizationID]
	if authAfter != authBefore {
		t.Fatalf("takeover changed pending authorization: before=%+v after=%+v", authBefore, authAfter)
	}
	if effect.InvocationCount() != 0 {
		t.Fatalf("effect invoked after failure/takeover: %d", effect.InvocationCount())
	}
	lastHistory := afterTakeover.History[len(afterTakeover.History)-1]
	if lastHistory.TransitionType != TransitionLeaseTakeover || lastHistory.PriorState != StateEffectStarted || lastHistory.State != StateEffectStarted {
		t.Fatalf("takeover did not publish at pending EffectStarted state: %+v", lastHistory)
	}

	identity8 := identity
	identity8.FencingGeneration = 8
	newOwner := &RecoveryCoordinator{Owner: "recovery-2", Generation: 2, FencingGeneration: 8, Journal: journal, Counter: counter, Effect: effect}
	recovered, err := newOwner.Recover(identity8)
	if !errors.Is(err, ErrEffectAmbiguous) || recovered.State != StateReconciliationRequired {
		t.Fatalf("pending-effect recovery=%+v err=%v", recovered, err)
	}
	final := journal.CloneSnapshot()
	if len(final.RetryAuthorizations) != 0 || effect.InvocationCount() != 0 {
		t.Fatalf("recovery authorized retry or invoked effect: retry=%d invocations=%d", len(final.RetryAuthorizations), effect.InvocationCount())
	}
	if ledgerFinal := final.EffectLedger[identity.ExternalEffectID]; ledgerFinal != ledgerBefore {
		t.Fatalf("pending ledger changed across unknown-effect recovery: before=%+v after=%+v", ledgerBefore, ledgerFinal)
	}
	viewFinal, _, _ := journal.Lookup(identity.OperationID)
	if viewFinal.ReconciliationBudget.Current != 1 || viewFinal.Latest.State != StateReconciliationRequired || viewFinal.Lease.RecoveryOwner != "recovery-2" {
		t.Fatalf("final recovery view=%+v", viewFinal)
	}
}

func TestBoundaryHookAccessSynchronized(t *testing.T) {
	journal := NewInMemoryJournal()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			journal.setBeforeExecutionAdmissionHook(nil)
			journal.setBeforeExecutionInvocationHook(nil)
			journal.setBeforeCounterAdvanceHook(nil)
			journal.setBeforeRetryAuthorizationHook(nil)
			journal.setBeforeRecoveryAdmissionHook(nil)
			journal.setBeforeRecoveryObservationHook(nil)
			journal.setBeforeTakeoverAdmissionHook(nil)
			journal.setBeforeExecutionFailureReleaseHook(nil)
		}()
		go func() {
			defer wg.Done()
			_ = journal.getBeforeExecutionAdmissionHook()
			_ = journal.getBeforeExecutionInvocationHook()
			_ = journal.getBeforeCounterAdvanceHook()
			_ = journal.getBeforeRetryAuthorizationHook()
			_ = journal.getBeforeRecoveryAdmissionHook()
			_ = journal.getBeforeRecoveryObservationHook()
			_ = journal.getBeforeTakeoverAdmissionHook()
			_ = journal.getBeforeExecutionFailureReleaseHook()
			_ = journal.Sequence()
		}()
	}
	wg.Wait()
}

type boundaryProbeExecutor struct {
	mu          sync.Mutex
	journal     *InMemoryJournal
	invocations uint64
	calls       []string
}

func (e *boundaryProbeExecutor) bindJournal(j *InMemoryJournal) {
	e.mu.Lock()
	e.journal = j
	e.mu.Unlock()
}

func (e *boundaryProbeExecutor) Execute(auth ExecutionAuthorization) (EffectStatus, error) {
	e.mu.Lock()
	journal := e.journal
	e.mu.Unlock()
	if journal == nil {
		return EffectNone, errors.New("probe executor not bound")
	}
	if err := journal.verifyExecutionAuthorization(auth); err != nil {
		return EffectNone, err
	}
	if journal.opMu.TryLock() {
		journal.opMu.Unlock()
		return EffectNone, errors.New("opMu was not held during effect callback")
	}
	view, ok, err := journal.Lookup(auth.OperationID)
	if err != nil || !ok || view.Latest.State != StateEffectStarted {
		return EffectNone, fmt.Errorf("callback journal lookup failed: ok=%v err=%v", ok, err)
	}
	snapshot := journal.CloneSnapshot()
	if len(snapshot.ExecutionAuthorizations) != 1 {
		return EffectNone, fmt.Errorf("callback snapshot authorization count=%d", len(snapshot.ExecutionAuthorizations))
	}
	_ = journal.Sequence()
	e.mu.Lock()
	e.invocations++
	e.calls = append(e.calls, "invoked")
	e.mu.Unlock()
	return EffectSucceeded, nil
}

func (e *boundaryProbeExecutor) Observe(EffectObservation) (EffectStatus, error) {
	return EffectUnknown, nil
}

func TestBoundaryCallbackRunsWithOpMuHeldAndMuReleased(t *testing.T) {
	journal := NewInMemoryJournal()
	counter := NewFakeMonotonicCounter(10)
	probe := &boundaryProbeExecutor{}
	identity := testIdentity()
	c := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: probe}
	if _, err := c.Prepare(identity); err != nil {
		t.Fatal(err)
	}
	advanceToEffect(t, c, identity, counter)
	completed, err := c.Execute(identity)
	if err != nil || completed.State != StateCompletionDurable {
		t.Fatalf("probe execution=%+v err=%v", completed, err)
	}
	probe.mu.Lock()
	invocations := probe.invocations
	probe.mu.Unlock()
	if invocations != 1 {
		t.Fatalf("probe invocations=%d want 1", invocations)
	}
	snapshot := journal.CloneSnapshot()
	ledger := snapshot.EffectLedger[identity.ExternalEffectID]
	if ledger.Status != EffectSucceeded || ledger.ExecutionCount != 1 || !ledger.InvocationStarted || !ledger.EffectObserved || !ledger.Committed {
		t.Fatalf("probe ledger=%+v", ledger)
	}
	auth := snapshot.ExecutionAuthorizations[ledger.AuthorizationID]
	if !auth.Consumed || !auth.InvocationStarted {
		t.Fatalf("probe authorization not consumed: %+v", auth)
	}
}

type boundaryLockProbeCounter struct {
	journal     *InMemoryJournal
	generation  uint64
	readCalls   uint64
	advanceCall uint64
	err         error
}

func (c *boundaryLockProbeCounter) checkLocks() error {
	if c.journal.opMu.TryLock() {
		c.journal.opMu.Unlock()
		return fmt.Errorf("counter callback did not hold opMu")
	}
	if _, ok, err := c.journal.Lookup("op-1"); err != nil || !ok {
		return fmt.Errorf("counter callback journal lookup ok=%v err=%v", ok, err)
	}
	_ = c.journal.CloneSnapshot()
	_ = c.journal.Sequence()
	return nil
}

func (c *boundaryLockProbeCounter) Read() (uint64, error) {
	c.readCalls++
	if err := c.checkLocks(); err != nil {
		c.err = err
		return 0, err
	}
	return c.generation, nil
}

func (c *boundaryLockProbeCounter) AdvanceFrom(expected, requested uint64) (uint64, error) {
	c.advanceCall++
	if err := c.checkLocks(); err != nil {
		c.err = err
		return c.generation, err
	}
	if c.generation != expected || requested != expected+1 {
		c.err = fmt.Errorf("counter probe mismatch expected=%d requested=%d generation=%d", expected, requested, c.generation)
		return c.generation, ErrCounterMismatch
	}
	c.generation = requested
	return c.generation, nil
}

type boundaryRecoveryObserver struct {
	journal *InMemoryJournal
	calls   uint64
	err     error
}

func (o *boundaryRecoveryObserver) bindJournal(j *InMemoryJournal) { o.journal = j }
func (o *boundaryRecoveryObserver) Execute(ExecutionAuthorization) (EffectStatus, error) {
	return EffectSucceeded, nil
}
func (o *boundaryRecoveryObserver) Observe(EffectObservation) (EffectStatus, error) {
	o.calls++
	if o.journal.opMu.TryLock() {
		o.journal.opMu.Unlock()
		o.err = fmt.Errorf("recovery observation did not hold opMu")
		return EffectUnknown, o.err
	}
	if _, ok, err := o.journal.Lookup("op-1"); err != nil || !ok {
		o.err = fmt.Errorf("recovery observation lookup ok=%v err=%v", ok, err)
		return EffectUnknown, o.err
	}
	_ = o.journal.CloneSnapshot()
	_ = o.journal.Sequence()
	return EffectSucceeded, nil
}

func TestBoundaryCounterCallbacksRunWithOpMuHeldAndMuReleased(t *testing.T) {
	journal := NewInMemoryJournal()
	identity := testIdentity()
	probeCounter := &boundaryLockProbeCounter{journal: journal, generation: 10}
	c := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: probeCounter, Effect: NewFakeEffectExecutor()}
	if _, err := c.Prepare(identity); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AdvanceIntent(identity); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AdvanceCounter(identity, 10); err != nil {
		t.Fatalf("advance counter err=%v", err)
	}
	if probeCounter.err != nil || probeCounter.readCalls != 1 || probeCounter.advanceCall != 1 {
		t.Fatalf("counter probe err=%v reads=%d advances=%d", probeCounter.err, probeCounter.readCalls, probeCounter.advanceCall)
	}
	if probeCounter.generation != 11 {
		t.Fatalf("probe counter generation=%d want 11", probeCounter.generation)
	}
	view, ok, err := journal.Lookup(identity.OperationID)
	if err != nil || !ok || view.Latest.State != StateTPMAdvancementConfirmed || view.CounterGeneration != 11 {
		t.Fatalf("counter probe view=%+v ok=%v err=%v", view, ok, err)
	}
}

func TestBoundaryRecoveryObservationCallbackRunsWithOpMuHeldAndMuReleased(t *testing.T) {
	c, journal, counter, effect, identity := prepared(t)
	advanceToEffect(t, c, identity, counter)
	effect.SetFault(FaultEffectSucceeded)
	journal.SetFailureBoundary(FailureAfterEffectInvocation)
	if _, err := c.Execute(identity); !errors.Is(err, ErrJournalCorrupt) {
		t.Fatalf("failure setup err=%v", err)
	}
	observer := &boundaryRecoveryObserver{}
	recoverer := &RecoveryCoordinator{Owner: "recovery-1", Generation: 1, FencingGeneration: 7, Journal: journal, Counter: counter, Effect: observer}
	completed, err := recoverer.Recover(identity)
	if err != nil || completed.State != StateCompletionDurable {
		t.Fatalf("recovery probe record=%+v err=%v", completed, err)
	}
	if observer.err != nil || observer.calls != 1 {
		t.Fatalf("observer probe err=%v calls=%d", observer.err, observer.calls)
	}
	if effect.InvocationCount() != 1 {
		t.Fatalf("recovery probe re-invoked effect: %d", effect.InvocationCount())
	}
}
