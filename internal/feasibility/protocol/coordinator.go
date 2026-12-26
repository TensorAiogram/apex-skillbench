package protocol

import "errors"

// RecoveryCoordinator holds the caller's claimed owner/generation/fencing
// context and delegates every authoritative state mutation to the journal.
// It maintains no independent operation state that can diverge from the
// journal.

type RecoveryCoordinator struct {
	Owner             string
	Generation        uint64
	FencingGeneration uint64
	Journal           JournalStore
	Counter           MonotonicCounter
	Effect            EffectExecutor
}

func (c *RecoveryCoordinator) validateLease(identity OperationIdentity) error {
	if c.Owner == "" || c.Generation == 0 || c.FencingGeneration == 0 {
		return ErrStaleOwner
	}
	if err := identity.Validate(); err != nil {
		return err
	}
	if identity.FencingGeneration != c.FencingGeneration {
		return ErrStaleFencing
	}
	return nil
}

func validateLeaseBinding(view OperationView, owner string, generation, fencing uint64) error {
	if view.Lease.RecoveryOwner != owner || view.Lease.RecoveryGeneration != generation {
		return ErrStaleOwner
	}
	if view.FencingGeneration != fencing || view.Identity.FencingGeneration != fencing {
		return ErrStaleFencing
	}
	return nil
}

func (c *RecoveryCoordinator) memoryJournal() (*InMemoryJournal, error) {
	journal, ok := c.Journal.(*InMemoryJournal)
	if !ok || journal == nil {
		return nil, ErrJournalCorrupt
	}
	return journal, nil
}

func (c *RecoveryCoordinator) reload(identity OperationIdentity) (OperationView, error) {
	view, ok, err := c.Journal.Lookup(identity.OperationID)
	if err != nil {
		return OperationView{}, err
	}
	if !ok {
		return OperationView{}, ErrOperationNotFound
	}
	if err := validateLeaseBinding(view, c.Owner, c.Generation, c.FencingGeneration); err != nil {
		return OperationView{}, err
	}
	if view.Identity != identity {
		return OperationView{}, ErrIdentityConflict
	}
	if view.Rollback.Status == RollbackDetectedStatus {
		return OperationView{}, ErrRollbackDetected
	}
	return view, nil
}

func transitionIdentity(view OperationView) OperationIdentity {
	i := view.Identity.Copy()
	i.FencingGeneration = view.FencingGeneration
	return i
}

func (c *RecoveryCoordinator) baseRecord(view OperationView, identity OperationIdentity, transition TransitionType, state State) Record {
	identity = transitionIdentity(view)
	return Record{
		Identity:           identity,
		TransitionType:     transition,
		PriorState:         view.Latest.State,
		State:              state,
		ExecutionAttempt:   view.Latest.ExecutionAttempt,
		ExecutionCount:     view.Latest.ExecutionCount,
		RecoveryOwner:      c.Owner,
		RecoveryGeneration: c.Generation,
		FencingGeneration:  view.FencingGeneration,
		CounterGeneration:  view.CounterGeneration,
		EvidenceDigest:     identity.Digest(),
		EvidenceAssurance:  AssuranceModelOnly,
	}
}

func (c *RecoveryCoordinator) Prepare(identity OperationIdentity) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	journal, err := c.memoryJournal()
	if err != nil {
		return Record{}, err
	}
	record, err := journal.CreateOperationWithIntent(CreationRequest{Identity: identity.Copy(), Lease: Lease{RecoveryOwner: c.Owner, RecoveryGeneration: c.Generation}})
	if errors.Is(err, ErrDuplicateRecord) {
		view, ok, lookupErr := journal.Lookup(identity.OperationID)
		if lookupErr == nil && ok && view.Identity == identity && view.Latest.State == StateIntentDurable {
			return view.Latest, nil
		}
	}
	return record, err
}

func (c *RecoveryCoordinator) AdvanceIntent(identity OperationIdentity) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	view, err := c.reload(identity)
	if err != nil {
		return Record{}, err
	}
	if view.Latest.State == StateIntentDurable {
		return view.Latest, nil
	}
	if view.Latest.State != StatePrepared {
		return Record{}, ErrInvalidTransition
	}
	record := c.baseRecord(view, identity, TransitionIntentDurable, StateIntentDurable)
	return c.Journal.AppendTransition(record)
}

func (c *RecoveryCoordinator) AdvanceCounter(identity OperationIdentity, expected uint64) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	journal, err := c.memoryJournal()
	if err != nil {
		return Record{}, err
	}
	return journal.RunAdvanceCounter(CounterAdvanceRequest{
		Identity:           identity.Copy(),
		Owner:              c.Owner,
		RecoveryGeneration: c.Generation,
		FencingGeneration:  c.FencingGeneration,
		ExpectedGeneration: expected,
		Counter:            c.Counter,
	})
}

func (c *RecoveryCoordinator) ReconcileCounter(identity OperationIdentity) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	journal, err := c.memoryJournal()
	if err != nil {
		return Record{}, err
	}
	return journal.RunReconcileCounter(CounterReconcileRequest{
		Identity:           identity.Copy(),
		Owner:              c.Owner,
		RecoveryGeneration: c.Generation,
		FencingGeneration:  c.FencingGeneration,
		Counter:            c.Counter,
	})
}

func (c *RecoveryCoordinator) AuthorizeRetry(identity OperationIdentity, evidence Evidence) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	journal, err := c.memoryJournal()
	if err != nil {
		return Record{}, err
	}
	return journal.RunAuthorizeRetry(RetryAuthorizationRequest{
		Identity:           identity.Copy(),
		Owner:              c.Owner,
		RecoveryGeneration: c.Generation,
		FencingGeneration:  c.FencingGeneration,
		Evidence:           evidence,
	})
}

func (c *RecoveryCoordinator) Execute(identity OperationIdentity) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	journal, err := c.memoryJournal()
	if err != nil {
		return Record{}, err
	}
	return journal.RunExecution(ExecutionRequest{
		Identity:           identity.Copy(),
		Owner:              c.Owner,
		RecoveryGeneration: c.Generation,
		FencingGeneration:  c.FencingGeneration,
		Effect:             c.Effect,
	})
}

// ProveAbsence is a legacy model helper. The caller-provided digest is not
// authenticated native evidence; it only constructs a MODEL_ONLY absence
// observation that the journal validates before issuing retry authorization.
func (c *RecoveryCoordinator) ProveAbsence(identity OperationIdentity, evidenceDigest string) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	if evidenceDigest == "" {
		return Record{}, ErrEvidenceInvalid
	}
	view, err := c.reload(identity)
	if err != nil {
		return Record{}, err
	}
	evidence := Evidence{
		EvidenceID:        evidenceDigest,
		AttemptID:         identity.AttemptID,
		ProtocolEpoch:     identity.ProtocolEpoch,
		OperationID:       identity.OperationID,
		ExternalEffectID:  identity.ExternalEffectID,
		EffectFingerprint: identity.EffectFingerprint,
		ExecutionAttempt:  view.Latest.ExecutionAttempt,
		ObserverID:        "fake-executor",
		ObservationType:   ObservationEffectAbsent,
		Result:            "absent",
		Assurance:         AssuranceModelOnly,
		EvidenceDigest:    evidenceDigest,
	}
	return c.AuthorizeRetry(identity, evidence)
}

func (c *RecoveryCoordinator) Recover(identity OperationIdentity) (Record, error) {
	if err := c.validateLease(identity); err != nil {
		return Record{}, err
	}
	journal, err := c.memoryJournal()
	if err != nil {
		return Record{}, err
	}
	return journal.RunRecover(RecoveryRequest{
		Identity:           identity.Copy(),
		Owner:              c.Owner,
		RecoveryGeneration: c.Generation,
		FencingGeneration:  c.FencingGeneration,
		Counter:            c.Counter,
		Effect:             c.Effect,
	})
}
