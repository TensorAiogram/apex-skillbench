package protocol

type RetryAuthorizationRequest struct {
	Identity           OperationIdentity
	Owner              string
	RecoveryGeneration uint64
	FencingGeneration  uint64
	Evidence           Evidence
}

func (j *InMemoryJournal) RunAuthorizeRetry(req RetryAuthorizationRequest) (Record, error) {
	if hook := j.getBeforeRetryAuthorizationHook(); hook != nil {
		hook()
	}
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.corrupt {
		return Record{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return Record{}, ErrRollbackDetected
	}
	view, ok := j.operations[req.Identity.OperationID]
	if !ok {
		return Record{}, ErrOperationNotFound
	}
	if err := validateJournalAuthorityLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration); err != nil {
		return Record{}, err
	}
	return j.authorizeRetryLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, req.Evidence)
}

type RecoveryRequest struct {
	Identity           OperationIdentity
	Owner              string
	RecoveryGeneration uint64
	FencingGeneration  uint64
	Counter            MonotonicCounter
	Effect             EffectExecutor
}

func (j *InMemoryJournal) RunRecover(req RecoveryRequest) (Record, error) {
	if bindable, ok := req.Effect.(interface{ bindJournal(*InMemoryJournal) }); ok {
		bindable.bindJournal(j)
	}
	if hook := j.getBeforeRecoveryAdmissionHook(); hook != nil {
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
	view, ok := j.operations[req.Identity.OperationID]
	if !ok {
		j.mu.Unlock()
		return Record{}, ErrOperationNotFound
	}
	if err := validateJournalAuthorityLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	if IsTerminal(view.Latest.State) {
		latest := view.Latest
		j.mu.Unlock()
		return latest, nil
	}
	if view.Latest.State == StateEffectObserved {
		evidence := view.Latest.Evidence
		rec, err := j.recordObservedLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, evidence, view.Latest.ExecutionAuthorizationID, view.Latest.RetryAuthorizationID)
		j.mu.Unlock()
		return rec, err
	}
	if _, outstanding := findUnresolvedCounterRequestLocked(view); outstanding {
		j.mu.Unlock()
		return j.reconcileCounterOpMuLocked(CounterReconcileRequest{
			Identity:           req.Identity,
			Owner:              req.Owner,
			RecoveryGeneration: req.RecoveryGeneration,
			FencingGeneration:  req.FencingGeneration,
			Counter:            req.Counter,
		})
	}
	if view.Latest.State != StateEffectStarted && view.Latest.State != StateReconciliationRequired {
		latest := view.Latest
		j.mu.Unlock()
		return latest, nil
	}
	if view.Latest.ExecutionAuthorizationID == "" && view.OutstandingEffectID == "" {
		latest := view.Latest
		j.mu.Unlock()
		return latest, nil
	}
	if view.CounterGeneration != 0 && req.Counter == nil {
		rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "recovery-counter-missing", view.Latest.ExecutionAuthorizationID, view.Latest.RetryAuthorizationID)
		j.mu.Unlock()
		if rerr != nil {
			return rec, rerr
		}
		return rec, ErrCounterUnavailable
	}
	if req.Counter != nil && view.CounterGeneration != 0 {
		expectedGeneration := view.CounterGeneration
		j.mu.Unlock()
		current, readErr := req.Counter.Read()
		j.mu.Lock()
		if j.corrupt {
			j.mu.Unlock()
			return Record{}, ErrJournalCorrupt
		}
		if j.rollbackRequested {
			j.mu.Unlock()
			return Record{}, ErrRollbackDetected
		}
		if err := validateJournalAuthorityLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		if readErr != nil {
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "recovery-counter-read:"+readErr.Error(), "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, readErr
		}
		if current != expectedGeneration {
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "recovery-counter-mismatch", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, ErrCounterMismatch
		}
	}
	if req.Effect == nil {
		rec, rerr := j.reconcileUnknownEffectLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "recovery-effect-missing", view.Latest.ExecutionAuthorizationID, view.Latest.RetryAuthorizationID)
		j.mu.Unlock()
		if rerr != nil {
			return rec, rerr
		}
		return rec, ErrEffectAmbiguous
	}
	attempt := view.Latest.ExecutionAttempt
	authorizationID := view.Latest.ExecutionAuthorizationID
	retryID := view.Latest.RetryAuthorizationID
	obs := EffectObservation{
		AttemptID:         req.Identity.AttemptID,
		ProtocolEpoch:     req.Identity.ProtocolEpoch,
		ExternalEffectID:  req.Identity.ExternalEffectID,
		OperationID:       req.Identity.OperationID,
		EffectFingerprint: req.Identity.EffectFingerprint,
		ExecutionAttempt:  attempt,
	}
	hook := j.hooks.beforeRecoveryObservation
	j.mu.Unlock()
	if hook != nil {
		hook()
	}
	status, observeErr := req.Effect.Observe(obs)
	j.mu.Lock()
	if j.corrupt {
		j.mu.Unlock()
		return Record{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		j.mu.Unlock()
		return Record{}, ErrRollbackDetected
	}
	if err := validateJournalAuthorityLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	switch {
	case observeErr != nil || status == EffectNone || status == EffectUnknown || status == EffectAmbiguous || status == EffectPartial || status == "":
		rec, rerr := j.reconcileUnknownEffectLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "recovery-effect-ambiguous", authorizationID, retryID)
		j.mu.Unlock()
		if rerr != nil {
			return rec, rerr
		}
		return rec, ErrEffectAmbiguous
	case status == EffectAbsent:
		evidence := modelEvidence(req.Identity, attempt, "model-recovery-absent", "model-recovery-absent", ObservationEffectAbsent, "absent")
		rec, err := j.authorizeRetryLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, evidence)
		j.mu.Unlock()
		return rec, err
	case status == EffectSucceeded:
		evidence := modelEvidence(req.Identity, attempt, "model-recovery-present", "model-recovery-present", ObservationEffectPresent, "present")
		rec, err := j.recordObservedLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, evidence, authorizationID, retryID)
		j.mu.Unlock()
		return rec, err
	default:
		rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "recovery-effect-unknown", authorizationID, retryID)
		j.mu.Unlock()
		if rerr != nil {
			return rec, rerr
		}
		return rec, ErrEffectAmbiguous
	}
}
