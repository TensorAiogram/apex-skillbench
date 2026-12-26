package protocol

import (
	"errors"
	"fmt"
)

type CounterAdvanceRequest struct {
	Identity           OperationIdentity
	Owner              string
	RecoveryGeneration uint64
	FencingGeneration  uint64
	ExpectedGeneration uint64
	Counter            MonotonicCounter
}

type CounterReconcileRequest struct {
	Identity           OperationIdentity
	Owner              string
	RecoveryGeneration uint64
	FencingGeneration  uint64
	Counter            MonotonicCounter
}

func findUnresolvedCounterRequestLocked(view *OperationView) (CounterRequest, bool) {
	var selected CounterRequest
	found := false
	for _, req := range view.CounterRequests {
		if !CounterRequestUnresolved(req.State) {
			continue
		}
		if !found || req.RequestedGeneration > selected.RequestedGeneration || (req.RequestedGeneration == selected.RequestedGeneration && req.CounterRequestID < selected.CounterRequestID) {
			selected = req
			found = true
		}
	}
	return selected, found
}

func (j *InMemoryJournal) RunAdvanceCounter(req CounterAdvanceRequest) (Record, error) {
	if hook := j.getBeforeCounterAdvanceHook(); hook != nil {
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
	if view.Latest.State == StateQuarantined {
		j.mu.Unlock()
		return Record{}, ErrQuarantined
	}
	if req.ExpectedGeneration == ^uint64(0) {
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-overflow", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrCounterMismatch
	}
	if _, outstanding := findUnresolvedCounterRequestLocked(view); outstanding {
		j.mu.Unlock()
		return Record{}, ErrCounterRequestUnresolved
	}
	if view.Latest.State == StateTPMAdvancementConfirmed {
		if view.CounterGeneration != 0 && view.CounterGeneration == req.ExpectedGeneration+1 {
			latest := view.Latest
			j.mu.Unlock()
			return latest, nil
		}
		j.mu.Unlock()
		return Record{}, ErrCounterMismatch
	}
	if view.Latest.State != StateIntentDurable && view.Latest.State != StateTPMAdvancementRequested {
		j.mu.Unlock()
		return Record{}, ErrInvalidTransition
	}
	if view.CounterGeneration != 0 && view.CounterGeneration != req.ExpectedGeneration {
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-generation-mismatch", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrCounterMismatch
	}

	requested := req.ExpectedGeneration + 1
	requestID := fmt.Sprintf("counter-%s-%d", req.Identity.OperationID, requested)
	counterReq := CounterRequest{
		CounterRequestID:    requestID,
		AttemptID:           req.Identity.AttemptID,
		ProtocolEpoch:       req.Identity.ProtocolEpoch,
		OperationID:         req.Identity.OperationID,
		ExternalEffectID:    req.Identity.ExternalEffectID,
		EffectFingerprint:   req.Identity.EffectFingerprint,
		ExpectedGeneration:  req.ExpectedGeneration,
		RequestedGeneration: requested,
		Owner:               req.Owner,
		RecoveryGeneration:  req.RecoveryGeneration,
		FencingGeneration:   req.FencingGeneration,
		State:               CounterRequestCreated,
		RequestDigest:       counterRequestDigestValue(req.Identity, req.ExpectedGeneration, requested),
	}
	stored, err := j.recordCounterRequestLocked(counterReq)
	if err != nil {
		if !errors.Is(err, ErrDuplicateRecord) {
			j.mu.Unlock()
			return Record{}, err
		}
		counterReq = stored
		if counterReq.State != CounterRequestCreated {
			j.mu.Unlock()
			return Record{}, ErrCounterRequestUnresolved
		}
	}
	counterReq.State = CounterAdvancementRequested
	if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}

	requestedRec := journalBaseRecord(view, req.Identity, TransitionCounterAdvancementRequested, StateTPMAdvancementRequested, req.Owner, req.RecoveryGeneration)
	requestedRec.CounterRequestID = requestID
	requestedRec.EvidenceID = requestID
	requestedRec.EvidenceDigest = counterReq.RequestDigest
	if _, err := j.appendOwnedTransitionLocked(requestedRec); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	if j.triggerFailureBoundaryLocked(FailureAfterCounterRequested) {
		latest := view.Latest
		j.mu.Unlock()
		return latest, ErrJournalCorrupt
	}
	if req.Counter == nil {
		counterReq = j.counterRequests[requestID]
		counterReq.State = CounterReconciliationRequired
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "counter-unavailable", "", "")
		j.mu.Unlock()
		if rerr != nil {
			return rec, rerr
		}
		return rec, ErrCounterUnavailable
	}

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
	counterReq = j.counterRequests[requestID]
	if readErr != nil {
		switch {
		case errors.Is(readErr, ErrResetDetected), errors.Is(readErr, ErrCounterUnexpected):
			counterReq.State = CounterResetDetected
			counterReq.ObservedGeneration = current
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-read:"+readErr.Error(), "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, readErr
		case errors.Is(readErr, ErrCounterUnavailable):
			counterReq.State = CounterReconciliationRequired
			counterReq.ObservedGeneration = current
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "counter-read-unavailable", "", "")
			j.mu.Unlock()
			if rerr != nil {
				return rec, rerr
			}
			return rec, readErr
		default:
			counterReq.State = CounterAdvancementFailed
			counterReq.ObservedGeneration = current
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-read-error", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, readErr
		}
	}
	if current < req.ExpectedGeneration {
		counterReq.State = CounterResetDetected
		counterReq.ObservedGeneration = current
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-regression", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrResetDetected
	}
	if current > req.ExpectedGeneration {
		counterReq.State = CounterResetDetected
		counterReq.ObservedGeneration = current
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-unexpected-generation", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrCounterMismatch
	}

	j.mu.Unlock()
	advanced, advanceErr := req.Counter.AdvanceFrom(req.ExpectedGeneration, requested)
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
	counterReq = j.counterRequests[requestID]
	if advanceErr != nil {
		counterReq.ObservedGeneration = advanced
		switch {
		case errors.Is(advanceErr, ErrResetDetected):
			counterReq.State = CounterResetDetected
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-reset", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, advanceErr
		case errors.Is(advanceErr, ErrCounterUnavailable) && advanced == requested:
			counterReq.State = CounterAdvancementLostAck
			counterReq.ObservedGeneration = advanced
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "counter-lost-ack", "", "")
			j.mu.Unlock()
			if rerr != nil {
				return rec, rerr
			}
			return rec, ErrCounterUnavailable
		case errors.Is(advanceErr, ErrCounterUnavailable):
			counterReq.State = CounterAdvancementFailed
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-fail-before-increment", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, advanceErr
		case errors.Is(advanceErr, ErrCounterUnexpected), errors.Is(advanceErr, ErrCounterMismatch):
			counterReq.State = CounterResetDetected
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-advance-rejected", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, advanceErr
		default:
			counterReq.State = CounterAdvancementFailed
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-advance-error", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, advanceErr
		}
	}
	if advanced != requested {
		counterReq.State = CounterReconciliationRequired
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-advance-mismatch", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrCounterMismatch
	}

	counterReq = j.noteCounterObservedLocked(counterReq, advanced)
	confirmed := journalBaseRecord(view, req.Identity, TransitionCounterAdvancementConfirmed, StateTPMAdvancementConfirmed, req.Owner, req.RecoveryGeneration)
	confirmed.CounterGeneration = advanced
	confirmed.CounterRequestID = requestID
	confirmed.EvidenceID = requestID
	confirmed.EvidenceDigest = counterReq.RequestDigest
	confirmedRec, err := j.appendOwnedTransitionLocked(confirmed)
	if err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	counterReq.State = CounterAdvancementConfirmed
	counterReq.ObservedGeneration = advanced
	if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
		j.mu.Unlock()
		return confirmedRec, err
	}
	j.mu.Unlock()
	return confirmedRec, nil
}

func (j *InMemoryJournal) RunReconcileCounter(req CounterReconcileRequest) (Record, error) {
	j.opMu.Lock()
	defer j.opMu.Unlock()
	return j.reconcileCounterOpMuLocked(req)
}

// reconcileCounterOpMuLocked requires opMu to be held by the caller.
func (j *InMemoryJournal) reconcileCounterOpMuLocked(req CounterReconcileRequest) (Record, error) {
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
	if view.Latest.State == StateTPMAdvancementConfirmed {
		if _, outstanding := findUnresolvedCounterRequestLocked(view); !outstanding {
			latest := view.Latest
			j.mu.Unlock()
			return latest, nil
		}
	}
	counterReq, outstanding := findUnresolvedCounterRequestLocked(view)
	if !outstanding {
		j.mu.Unlock()
		return Record{}, ErrCounterRequestConflict
	}
	if counterReq.AttemptID != req.Identity.AttemptID || counterReq.ProtocolEpoch != req.Identity.ProtocolEpoch || counterReq.OperationID != req.Identity.OperationID || counterReq.ExternalEffectID != req.Identity.ExternalEffectID || counterReq.EffectFingerprint != req.Identity.EffectFingerprint {
		j.mu.Unlock()
		return Record{}, ErrCounterRequestConflict
	}
	if counterReq.Owner != req.Owner || counterReq.RecoveryGeneration != req.RecoveryGeneration {
		j.mu.Unlock()
		return Record{}, ErrStaleOwner
	}
	if counterReq.FencingGeneration != req.FencingGeneration {
		j.mu.Unlock()
		return Record{}, ErrStaleFencing
	}
	if view.Latest.State != StateTPMAdvancementRequested && view.Latest.State != StateReconciliationRequired {
		j.mu.Unlock()
		return Record{}, ErrInvalidTransition
	}
	if req.Counter == nil {
		if counterReq.State == CounterAdvancementRequested || counterReq.State == CounterAdvancementLostAck {
			counterReq.State = CounterReconciliationRequired
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
		}
		rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "counter-reconcile-unavailable", "", "")
		j.mu.Unlock()
		if rerr != nil {
			return rec, rerr
		}
		return rec, ErrCounterUnavailable
	}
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
	counterReq = j.counterRequests[counterReq.CounterRequestID]
	if readErr != nil {
		switch {
		case errors.Is(readErr, ErrResetDetected), errors.Is(readErr, ErrCounterUnexpected):
			counterReq.State = CounterResetDetected
			counterReq.ObservedGeneration = current
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-reconcile-read:"+readErr.Error(), "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, readErr
		case errors.Is(readErr, ErrCounterUnavailable):
			if counterReq.State == CounterAdvancementRequested || counterReq.State == CounterAdvancementLostAck {
				counterReq.State = CounterReconciliationRequired
				if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
					j.mu.Unlock()
					return Record{}, err
				}
			}
			rec, rerr := j.reconciliationLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, "counter-reconcile-unavailable", "", "")
			j.mu.Unlock()
			if rerr != nil {
				return rec, rerr
			}
			return rec, readErr
		default:
			counterReq.State = CounterAdvancementFailed
			counterReq.ObservedGeneration = current
			if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
				j.mu.Unlock()
				return Record{}, err
			}
			rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-reconcile-read-error", "", "")
			j.mu.Unlock()
			if qerr != nil {
				return rec, qerr
			}
			return rec, readErr
		}
	}
	if current == counterReq.RequestedGeneration {
		counterReq = j.noteCounterObservedLocked(counterReq, current)
		confirmed := journalBaseRecord(view, req.Identity, TransitionCounterAdvancementConfirmed, StateTPMAdvancementConfirmed, req.Owner, req.RecoveryGeneration)
		confirmed.CounterGeneration = current
		confirmed.CounterRequestID = counterReq.CounterRequestID
		confirmed.EvidenceID = counterReq.CounterRequestID
		confirmed.EvidenceDigest = counterReq.RequestDigest
		confirmedRec, err := j.appendOwnedTransitionLocked(confirmed)
		if err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		counterReq.State = CounterAdvancementConfirmed
		counterReq.ObservedGeneration = current
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return confirmedRec, err
		}
		j.mu.Unlock()
		return confirmedRec, nil
	}
	if current < counterReq.ExpectedGeneration {
		counterReq.State = CounterResetDetected
		counterReq.ObservedGeneration = current
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-reconcile-regression", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrResetDetected
	}
	if current == counterReq.ExpectedGeneration {
		counterReq.State = CounterAdvancementFailed
		counterReq.ObservedGeneration = current
		if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
			j.mu.Unlock()
			return Record{}, err
		}
		rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-reconcile-not-advanced", "", "")
		j.mu.Unlock()
		if qerr != nil {
			return rec, qerr
		}
		return rec, ErrCounterUnavailable
	}
	counterReq.State = CounterResetDetected
	counterReq.ObservedGeneration = current
	if _, err := j.updateCounterRequestLocked(counterReq); err != nil {
		j.mu.Unlock()
		return Record{}, err
	}
	rec, qerr := j.quarantineLocked(view, req.Identity, req.Owner, req.RecoveryGeneration, req.FencingGeneration, "counter-reconcile-unexpected", "", "")
	j.mu.Unlock()
	if qerr != nil {
		return rec, qerr
	}
	return rec, ErrCounterMismatch
}
