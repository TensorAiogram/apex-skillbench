package protocol

import "errors"

type ExecutionRequest struct {
	Identity           OperationIdentity
	Owner              string
	RecoveryGeneration uint64
	FencingGeneration  uint64
	Effect             EffectExecutor
}

func (j *InMemoryJournal) triggerFailureBoundaryLocked(boundary JournalFailureBoundary) bool {
	if j.failureBoundary == boundary {
		j.failureBoundary = ""
		return true
	}
	return false
}

func modelEvidence(identity OperationIdentity, attempt uint64, evidenceID, digest string, observation ObservationType, result string) Evidence {
	return Evidence{
		EvidenceID:        evidenceID,
		AttemptID:         identity.AttemptID,
		ProtocolEpoch:     identity.ProtocolEpoch,
		OperationID:       identity.OperationID,
		ExternalEffectID:  identity.ExternalEffectID,
		EffectFingerprint: identity.EffectFingerprint,
		ExecutionAttempt:  attempt,
		ObserverID:        "fake-executor",
		ObservationType:   observation,
		Result:            result,
		Assurance:         AssuranceModelOnly,
		EvidenceDigest:    digest,
	}
}

func (j *InMemoryJournal) RunExecution(req ExecutionRequest) (Record, error) {
	if bindable, ok := req.Effect.(interface{ bindJournal(*InMemoryJournal) }); ok {
		bindable.bindJournal(j)
	}
	if hook := j.getBeforeExecutionAdmissionHook(); hook != nil {
		hook()
	}
	j.opMu.Lock()
	defer j.opMu.Unlock()

	j.mu.Lock()
	if j.corrupt {
		j.mu.Unlock()
		return Record{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		j.mu.Unlock()
		return Record{}, ErrRollbackDetected
	}
	if req.Effect == nil {
		j.mu.Unlock()
		return Record{}, ErrEffectAmbiguous
	}
	view, ok := j.operations[req.Identity.OperationID]
	if !ok {
		j.mu.Unlock()
		return Record{}, ErrOperationNotFound
	}
	if err := validateJournalAuthorityLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	state := view.Latest.State
	if state == StateQuarantined {
		j.mu.Unlock()
		return Record{}, ErrQuarantined
	}
	if state != StateTPMAdvancementConfirmed && state != StateAbsenceProven {
		j.mu.Unlock()
		return Record{}, ErrInvalidTransition
	}
	if view.CounterGeneration == 0 {
		j.mu.Unlock()
		return Record{}, ErrCounterMismatch
	}
	if view.ReconciliationBudget.Current >= view.ReconciliationBudget.Maximum && state != StateTPMAdvancementConfirmed {
		j.mu.Unlock()
		return Record{}, ErrBudgetExhausted
	}

	attempt := view.Latest.ExecutionAttempt
	retryID := ""
	if state == StateAbsenceProven {
		if view.RetryAuthorizationID == "" || view.RetryAuthorizationConsumed {
			j.mu.Unlock()
			return Record{}, ErrRetryUnauthorized
		}
		retry, ok := j.retryAuthorizations[view.RetryAuthorizationID]
		if !ok || retry.Consumed {
			j.mu.Unlock()
			return Record{}, ErrRetryUnauthorized
		}
		if retry.AttemptID != req.Identity.AttemptID || retry.ProtocolEpoch != req.Identity.ProtocolEpoch || retry.OperationID != req.Identity.OperationID || retry.ExternalEffectID != req.Identity.ExternalEffectID || retry.EffectFingerprint != req.Identity.EffectFingerprint {
			j.mu.Unlock()
			return Record{}, ErrRetryUnauthorized
		}
		if retry.Owner != req.Owner || retry.RecoveryGeneration != req.RecoveryGeneration {
			j.mu.Unlock()
			return Record{}, ErrStaleOwner
		}
		if retry.FencingGeneration != req.FencingGeneration {
			j.mu.Unlock()
			return Record{}, ErrStaleFencing
		}
		if retry.ExecutionAttempt != view.Latest.ExecutionAttempt || retry.ExecutionAttempt <= 1 || retry.EvidenceID == "" || retry.EvidenceDigest == "" {
			j.mu.Unlock()
			return Record{}, ErrRetryUnauthorized
		}
		attempt = retry.ExecutionAttempt
		retryID = retry.RetryAuthorizationID
	} else if view.Latest.ExecutionAttempt != 1 {
		j.mu.Unlock()
		return Record{}, ErrExecutionAuthorizationInvalid
	}

	auth, err := j.issueExecutionAuthorizationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, attempt, retryID)
	if err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	authorized := journalBaseRecord(view, req.Identity, TransitionEffectAuthorized, StateEffectAuthorized, req.Owner, req.RecoveryGeneration)
	authorized.ExecutionAttempt = attempt
	authorized.ExecutionCount = view.Latest.ExecutionCount
	authorized.EvidenceDigest = req.Identity.Digest()
	authorized.ExecutionAuthorizationID = auth.AuthorizationID
	authorized.RetryAuthorizationID = retryID
	if _, err := j.appendOwnedTransitionLocked(authorized); err != nil {
		delete(j.executionAuthorizations, auth.AuthorizationID)
		delete(view.ExecutionAuthorizations, auth.AuthorizationID)
		j.mu.Unlock()
		return Record{}, err
	}
	started := journalBaseRecord(view, req.Identity, TransitionEffectStarted, StateEffectStarted, req.Owner, req.RecoveryGeneration)
	started.ExecutionAttempt = attempt
	started.ExecutionCount = view.Latest.ExecutionCount
	started.EvidenceDigest = "effect-started:" + req.Identity.ExternalEffectID
	started.ExecutionAuthorizationID = auth.AuthorizationID
	started.RetryAuthorizationID = retryID
	startedRec, err := j.appendOwnedTransitionLocked(started)
	if err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	if retryID != "" {
		retry := j.retryAuthorizations[retryID]
		retry.Consumed = true
		retry.ConsumedByExecutionAuthorizationID = auth.AuthorizationID
		retry.ConsumedJournalSequence = startedRec.JournalSequence
		j.retryAuthorizations[retryID] = retry
		view.RetryAuthorizations[retryID] = retry
		view.RetryAuthorizationConsumed = true
	}

	previousCount := uint64(0)
	if existing, ok := j.effectLedger[req.Identity.ExternalEffectID]; ok {
		previousCount = existing.ExecutionCount
	}
	entry := EffectLedgerEntry{
		Identity:            req.Identity.Copy(),
		AuthorizedAttempt:   attempt,
		ExecutionCount:      previousCount,
		Status:              EffectPending,
		AuthorizationRecord: startedRec.RecordDigest,
		AuthorizationID:     auth.AuthorizationID,
	}
	if err := j.recordEffectEntryLocked(entry); err != nil {
		j.mu.Unlock()
		return startedRec, err
	}
	if j.triggerFailureBoundaryLocked(FailureAfterExecutionAdmission) {
		latest := view.Latest
		failureHook := j.hooks.beforeExecutionFailureRelease
		j.mu.Unlock()
		if failureHook != nil {
			failureHook()
		}
		return latest, ErrJournalCorrupt
	}

	invocationHook := j.hooks.beforeExecutionInvocation
	j.mu.Unlock()
	if invocationHook != nil {
		invocationHook()
	}
	status, effectErr := req.Effect.Execute(auth)
	j.mu.Lock()
	if j.corrupt {
		j.mu.Unlock()
		return view.Latest, ErrJournalCorrupt
	}
	if err := validateJournalAuthorityLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	issued, ok := j.executionAuthorizations[auth.AuthorizationID]
	if !ok {
		j.mu.Unlock()
		return Record{}, ErrExecutionAuthorizationInvalid
	}
	invoked := issued.Consumed
	ledgerStatus := status
	if ledgerStatus == "" {
		ledgerStatus = EffectUnknown
	}
	if effectErr != nil && (status == EffectNone || status == "") {
		ledgerStatus = EffectUnknown
	}
	entry = EffectLedgerEntry{
		Identity:            req.Identity.Copy(),
		AuthorizedAttempt:   attempt,
		ExecutionCount:      previousCount,
		Status:              ledgerStatus,
		AuthorizationRecord: startedRec.RecordDigest,
		AuthorizationID:     auth.AuthorizationID,
		InvocationStarted:   invoked,
	}
	if invoked {
		entry.ActualAttempt = attempt
		entry.ExecutionCount = previousCount + 1
	}
	if err := j.recordEffectEntryLocked(entry); err != nil {
		j.mu.Unlock()
		return view.Latest, err
	}
	if j.triggerFailureBoundaryLocked(FailureAfterEffectInvocation) {
		latest := view.Latest
		j.mu.Unlock()
		return latest, ErrJournalCorrupt
	}

	if !invoked {
		rec, reconcileErr := j.reconcileUnknownEffectLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "authorization-not-consumed", auth.AuthorizationID, retryID)
		j.mu.Unlock()
		if reconcileErr != nil {
			return rec, reconcileErr
		}
		return rec, ErrExecutionAuthorizationInvalid
	}

	if status == EffectSucceeded && effectErr == nil {
		evidence := modelEvidence(req.Identity, attempt, "model-effect-success", "model-effect-success", ObservationEffectPresent, "present")
		if err := evidence.Validate(req.Identity); err != nil {
			j.mu.Unlock()
			return view.Latest, err
		}
		observed := journalBaseRecord(view, req.Identity, TransitionEffectObserved, StateEffectObserved, req.Owner, req.RecoveryGeneration)
		observed.ExecutionAttempt = attempt
		observed.ExecutionCount = view.Latest.ExecutionCount + 1
		observed.Evidence = evidence
		observed.EvidenceID = evidence.EvidenceID
		observed.EvidenceDigest = evidence.EvidenceDigest
		observed.EvidenceAssurance = AssuranceModelOnly
		observed.ObservationType = evidence.ObservationType
		observed.ExecutionAuthorizationID = auth.AuthorizationID
		observed.RetryAuthorizationID = retryID
		observedRec, err := j.appendOwnedTransitionLocked(observed)
		if err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		entry.EffectObserved = true
		entry.Evidence = evidence
		if err := j.recordEffectEntryLocked(entry); err != nil {
			j.mu.Unlock()
			return observedRec, err
		}
		if j.triggerFailureBoundaryLocked(FailureAfterEffectObserved) {
			j.mu.Unlock()
			return observedRec, ErrJournalCorrupt
		}
		completed := journalBaseRecord(view, req.Identity, TransitionCompletionDurable, StateCompletionDurable, req.Owner, req.RecoveryGeneration)
		completed.ExecutionAttempt = attempt
		completed.ExecutionCount = observedRec.ExecutionCount
		completed.Evidence = evidence
		completed.EvidenceID = evidence.EvidenceID
		completed.EvidenceDigest = evidence.EvidenceDigest
		completed.EvidenceAssurance = AssuranceModelOnly
		completed.ObservationType = evidence.ObservationType
		completed.ExecutionAuthorizationID = auth.AuthorizationID
		completed.RetryAuthorizationID = retryID
		completedRec, err := j.appendOwnedTransitionLocked(completed)
		if err != nil {
			j.mu.Unlock()
			return observedRec, err
		}
		entry.Committed = true
		if err := j.recordEffectEntryLocked(entry); err != nil {
			j.mu.Unlock()
			return completedRec, err
		}
		j.mu.Unlock()
		return completedRec, nil
	}

	rec, reconcileErr := j.reconcileUnknownEffectLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "effect-ambiguous", auth.AuthorizationID, retryID)
	j.mu.Unlock()
	if reconcileErr != nil {
		return rec, reconcileErr
	}
	if effectErr != nil && (errors.Is(effectErr, ErrExecutionAuthorizationInvalid) || errors.Is(effectErr, ErrExecutionAuthorizationReplay) || errors.Is(effectErr, ErrStaleOwner) || errors.Is(effectErr, ErrStaleFencing) || errors.Is(effectErr, ErrRetryUnauthorized)) {
		return rec, effectErr
	}
	return rec, ErrEffectAmbiguous
}
