package protocol

import "fmt"

func (j *InMemoryJournal) quarantineLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration, fencingGeneration uint64, cause, authID, retryID string) (Record, error) {
	if IsTerminal(view.Latest.State) {
		return view.Latest, ErrQuarantined
	}
	r := journalBaseRecord(view, identity, TransitionQuarantined, StateQuarantined, owner, recoveryGeneration)
	r.EvidenceDigest = "quarantine:" + cause
	r.ExecutionAuthorizationID = authID
	r.RetryAuthorizationID = retryID
	return j.appendOwnedTransitionLocked(r)
}

func (j *InMemoryJournal) reconciliationLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration uint64, cause, authID, retryID string) (Record, error) {
	if IsTerminal(view.Latest.State) {
		return view.Latest, ErrQuarantined
	}
	if view.Latest.State == StateReconciliationRequired {
		return view.Latest, nil
	}
	r := journalBaseRecord(view, identity, TransitionReconciliationRequired, StateReconciliationRequired, owner, recoveryGeneration)
	r.EvidenceDigest = "reconciliation:" + cause
	r.ExecutionAuthorizationID = authID
	r.RetryAuthorizationID = retryID
	return j.appendOwnedTransitionLocked(r)
}

func (j *InMemoryJournal) reconcileUnknownEffectLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration uint64, cause, authID, retryID string) (Record, error) {
	view.ReconciliationBudget.Current++
	if view.ReconciliationBudget.Current >= view.ReconciliationBudget.Maximum {
		return j.quarantineLocked(view, identity, owner, recoveryGeneration, view.FencingGeneration, "reconciliation-budget-exhausted", authID, retryID)
	}
	return j.reconciliationLocked(view, identity, owner, recoveryGeneration, cause, authID, retryID)
}

func (j *InMemoryJournal) recordObservedLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration uint64, evidence Evidence, authID, retryID string) (Record, error) {
	if err := evidence.Validate(identity); err != nil {
		return Record{}, err
	}
	if evidence.Assurance != AssuranceModelOnly {
		return Record{}, ErrEvidenceInvalid
	}
	if evidence.ExecutionAttempt != view.Latest.ExecutionAttempt || evidence.ObservationType != ObservationEffectPresent {
		return Record{}, ErrEvidenceInvalid
	}
	ledger, hasLedger := j.effectLedger[identity.ExternalEffectID]
	if !hasLedger || !ledger.InvocationStarted || ledger.AuthorizationID == "" {
		return Record{}, ErrExternalEffectConflict
	}
	observed := view.Latest
	if view.Latest.State != StateEffectObserved {
		r := journalBaseRecord(view, identity, TransitionEffectObserved, StateEffectObserved, owner, recoveryGeneration)
		r.ExecutionAttempt = view.Latest.ExecutionAttempt
		r.ExecutionCount = view.Latest.ExecutionCount + 1
		r.Evidence = evidence
		r.EvidenceID = evidence.EvidenceID
		r.EvidenceDigest = evidence.EvidenceDigest
		r.EvidenceAssurance = AssuranceModelOnly
		r.ObservationType = evidence.ObservationType
		r.ExecutionAuthorizationID = authID
		r.RetryAuthorizationID = retryID
		var err error
		observed, err = j.appendOwnedTransitionLocked(r)
		if err != nil {
			return Record{}, err
		}
	}
	if authID == "" {
		authID = observed.ExecutionAuthorizationID
	}
	if retryID == "" {
		retryID = observed.RetryAuthorizationID
	}
	completed := journalBaseRecord(view, identity, TransitionCompletionDurable, StateCompletionDurable, owner, recoveryGeneration)
	completed.ExecutionAttempt = observed.ExecutionAttempt
	completed.ExecutionCount = observed.ExecutionCount
	completed.Evidence = evidence
	completed.EvidenceID = evidence.EvidenceID
	completed.EvidenceDigest = evidence.EvidenceDigest
	completed.EvidenceAssurance = AssuranceModelOnly
	completed.ObservationType = evidence.ObservationType
	completed.ExecutionAuthorizationID = authID
	completed.RetryAuthorizationID = retryID
	record, err := j.appendOwnedTransitionLocked(completed)
	if err != nil {
		return record, err
	}
	observedEntry := ledger
	observedEntry.Status = EffectSucceeded
	observedEntry.EffectObserved = true
	observedEntry.Committed = false
	observedEntry.Evidence = evidence
	if err := j.recordEffectEntryLocked(observedEntry); err != nil {
		return record, err
	}
	committedEntry := observedEntry
	committedEntry.Committed = true
	if err := j.recordEffectEntryLocked(committedEntry); err != nil {
		return record, err
	}
	return record, nil
}

func (j *InMemoryJournal) authorizeRetryLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration, fencingGeneration uint64, evidence Evidence) (Record, error) {
	if err := evidence.Validate(identity); err != nil {
		return Record{}, err
	}
	if evidence.Assurance != AssuranceModelOnly || evidence.ObservationType != ObservationEffectAbsent {
		return Record{}, ErrEvidenceInvalid
	}
	if view.Lease.RecoveryOwner != owner || view.Lease.RecoveryGeneration != recoveryGeneration {
		return Record{}, ErrStaleOwner
	}
	if view.FencingGeneration != fencingGeneration || view.Identity.FencingGeneration != fencingGeneration {
		return Record{}, ErrStaleFencing
	}
	if view.Latest.State == StateQuarantined {
		return Record{}, ErrQuarantined
	}
	if view.Latest.State != StateEffectStarted && view.Latest.State != StateReconciliationRequired {
		return Record{}, ErrInvalidTransition
	}
	if evidence.ExecutionAttempt != view.Latest.ExecutionAttempt {
		return Record{}, ErrEvidenceInvalid
	}
	next := view.Latest.ExecutionAttempt + 1
	if next == 0 {
		return Record{}, ErrRetryUnauthorized
	}
	retryID := fmt.Sprintf("retry-auth-%s-%d", identity.OperationID, next)
	if _, exists := j.retryAuthorizations[retryID]; exists {
		return Record{}, ErrRetryUnauthorized
	}
	for _, existing := range j.retryAuthorizations {
		if existing.AttemptID == identity.AttemptID && existing.ProtocolEpoch == identity.ProtocolEpoch && existing.OperationID == identity.OperationID && existing.ExecutionAttempt == next && !existing.Consumed {
			return Record{}, ErrRetryUnauthorized
		}
	}
	ra := RetryAuthorization{
		RetryAuthorizationID: retryID,
		AttemptID:            identity.AttemptID,
		ProtocolEpoch:        identity.ProtocolEpoch,
		OperationID:          identity.OperationID,
		ExternalEffectID:     identity.ExternalEffectID,
		EffectFingerprint:    identity.EffectFingerprint,
		Owner:                owner,
		RecoveryGeneration:   recoveryGeneration,
		FencingGeneration:    fencingGeneration,
		ExecutionAttempt:     next,
		EvidenceID:           evidence.EvidenceID,
		EvidenceDigest:       evidence.EvidenceDigest,
	}
	j.retryAuthorizations[retryID] = ra
	view.RetryAuthorizations[retryID] = ra
	r := journalBaseRecord(view, identity, TransitionRetryAuthorized, StateAbsenceProven, owner, recoveryGeneration)
	r.PriorState = view.Latest.State
	r.ExecutionAttempt = next
	r.ExecutionCount = view.Latest.ExecutionCount
	r.Evidence = evidence
	r.EvidenceID = evidence.EvidenceID
	r.EvidenceDigest = evidence.EvidenceDigest
	r.EvidenceAssurance = AssuranceModelOnly
	r.ObservationType = evidence.ObservationType
	r.RetryAuthorizationID = retryID
	record, err := j.appendOwnedTransitionLocked(r)
	if err != nil {
		delete(j.retryAuthorizations, retryID)
		delete(view.RetryAuthorizations, retryID)
		return Record{}, err
	}
	return record, nil
}
