package protocol

import (
	"crypto/sha256"
	"fmt"
	"math"
)

// ExecutionAuthorization is issued only by InMemoryJournal inside its
// journal-owned admission transaction. It is validated again and atomically
// consumed against journal authority at the moment of effect invocation.
//
// The unexported journal pointer and runtime journal lookup are model-level
// checks. This in-memory Go protocol does not claim cryptographic
// unforgeability against arbitrary code in the same process.
type ExecutionAuthorization struct {
	AuthorizationID      string
	AttemptID            string
	ProtocolEpoch        ProtocolEpoch
	OperationID          string
	ExternalEffectID     string
	EffectFingerprint    string
	ExecutionAttempt     uint64
	Owner                string
	RecoveryGeneration   uint64
	FencingGeneration    uint64
	RetryAuthorizationID string

	Consumed                bool
	InvocationStarted       bool
	ConsumedJournalSequence uint64
	journal                 *InMemoryJournal
}

func sameExecutionAuthorizationBinding(a, b ExecutionAuthorization) bool {
	return a.AuthorizationID == b.AuthorizationID &&
		a.AttemptID == b.AttemptID &&
		a.ProtocolEpoch == b.ProtocolEpoch &&
		a.OperationID == b.OperationID &&
		a.ExternalEffectID == b.ExternalEffectID &&
		a.EffectFingerprint == b.EffectFingerprint &&
		a.ExecutionAttempt == b.ExecutionAttempt &&
		a.Owner == b.Owner &&
		a.RecoveryGeneration == b.RecoveryGeneration &&
		a.FencingGeneration == b.FencingGeneration &&
		a.RetryAuthorizationID == b.RetryAuthorizationID &&
		a.journal == b.journal
}

// RetryAuthorization is journal-owned and consumed atomically with execution
// admission before a retry can be invoked.
type RetryAuthorization struct {
	RetryAuthorizationID string
	AttemptID            string
	ProtocolEpoch        ProtocolEpoch
	OperationID          string
	ExternalEffectID     string
	EffectFingerprint    string
	Owner                string
	RecoveryGeneration   uint64
	FencingGeneration    uint64
	ExecutionAttempt     uint64
	EvidenceID           string
	EvidenceDigest       string

	Consumed                           bool
	ConsumedByExecutionAuthorizationID string
	ConsumedJournalSequence            uint64
}

type journalHooks struct {
	beforeExecutionAdmission      func()
	beforeExecutionInvocation     func()
	beforeCounterAdvance          func()
	beforeRetryAuthorization      func()
	beforeRecoveryAdmission       func()
	beforeRecoveryObservation     func()
	beforeTakeoverAdmission       func()
	beforeExecutionFailureRelease func()
}

func (j *InMemoryJournal) setBeforeExecutionAdmissionHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeExecutionAdmission = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeExecutionInvocationHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeExecutionInvocation = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeCounterAdvanceHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeCounterAdvance = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeRetryAuthorizationHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeRetryAuthorization = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeRecoveryAdmissionHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeRecoveryAdmission = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeRecoveryObservationHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeRecoveryObservation = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeTakeoverAdmissionHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeTakeoverAdmission = fn
	j.mu.Unlock()
}
func (j *InMemoryJournal) setBeforeExecutionFailureReleaseHook(fn func()) {
	j.mu.Lock()
	j.hooks.beforeExecutionFailureRelease = fn
	j.mu.Unlock()
}

func (j *InMemoryJournal) getBeforeExecutionAdmissionHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeExecutionAdmission
}
func (j *InMemoryJournal) getBeforeExecutionInvocationHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeExecutionInvocation
}
func (j *InMemoryJournal) getBeforeExecutionFailureReleaseHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeExecutionFailureRelease
}
func (j *InMemoryJournal) getBeforeCounterAdvanceHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeCounterAdvance
}
func (j *InMemoryJournal) getBeforeRetryAuthorizationHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeRetryAuthorization
}
func (j *InMemoryJournal) getBeforeRecoveryAdmissionHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeRecoveryAdmission
}
func (j *InMemoryJournal) getBeforeRecoveryObservationHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeRecoveryObservation
}
func (j *InMemoryJournal) getBeforeTakeoverAdmissionHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hooks.beforeTakeoverAdmission
}

// CounterRequest transition table. CONFIRMED, FAILED and RESET_DETECTED are
// terminal resolution states. An unresolved request is one whose state is
// CREATED, REQUESTED, LOST_ACK or RECONCILIATION_REQUIRED.
var counterAllowed = map[CounterRequestState][]CounterRequestState{
	CounterRequestCreated:         {CounterAdvancementRequested, CounterAdvancementFailed, CounterResetDetected, CounterReconciliationRequired},
	CounterAdvancementRequested:   {CounterAdvancementConfirmed, CounterAdvancementLostAck, CounterAdvancementFailed, CounterResetDetected, CounterReconciliationRequired},
	CounterAdvancementLostAck:     {CounterAdvancementConfirmed, CounterAdvancementFailed, CounterResetDetected, CounterReconciliationRequired},
	CounterReconciliationRequired: {CounterAdvancementConfirmed, CounterAdvancementFailed, CounterResetDetected},
	CounterAdvancementConfirmed:   {},
	CounterAdvancementFailed:      {},
	CounterResetDetected:          {},
}

func knownCounterRequestState(s CounterRequestState) bool {
	_, ok := counterAllowed[s]
	return ok
}

func CanTransitionCounterRequest(from, to CounterRequestState) bool {
	if !knownCounterRequestState(from) || !knownCounterRequestState(to) {
		return false
	}
	if from == to {
		return false
	}
	for _, candidate := range counterAllowed[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

func ValidateCounterRequestTransition(from, to CounterRequestState) error {
	if !knownCounterRequestState(from) || !knownCounterRequestState(to) {
		return fmt.Errorf("%w: unknown counter request state %s -> %s", ErrInvalidTransition, from, to)
	}
	if !CanTransitionCounterRequest(from, to) {
		return fmt.Errorf("%w: counter request %s -> %s", ErrInvalidTransition, from, to)
	}
	return nil
}

// CounterRequestUnresolved reports whether a request state still blocks a new
// counter advancement or requires reconciliation.
func CounterRequestUnresolved(s CounterRequestState) bool {
	switch s {
	case CounterRequestCreated, CounterAdvancementRequested, CounterAdvancementLostAck, CounterReconciliationRequired:
		return true
	default:
		return false
	}
}

func validateJournalAuthorityLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration, fencingGeneration uint64) error {
	if view == nil {
		return ErrOperationNotFound
	}
	if owner == "" || recoveryGeneration == 0 || fencingGeneration == 0 {
		return ErrStaleOwner
	}
	if err := identity.Validate(); err != nil {
		return err
	}
	if view.Lease.RecoveryOwner != owner || view.Lease.RecoveryGeneration != recoveryGeneration {
		return ErrStaleOwner
	}
	baseIdentity := view.Identity.Copy()
	baseIdentity.FencingGeneration = 0
	candidate := identity.Copy()
	candidate.FencingGeneration = 0
	if baseIdentity != candidate {
		return ErrIdentityConflict
	}
	if view.FencingGeneration != fencingGeneration || view.Identity.FencingGeneration != fencingGeneration || identity.FencingGeneration != fencingGeneration {
		return ErrStaleFencing
	}
	return nil
}

func journalBaseRecord(view *OperationView, identity OperationIdentity, transition TransitionType, state State, owner string, recoveryGeneration uint64) Record {
	bound := view.Identity.Copy()
	bound.FencingGeneration = view.FencingGeneration
	return Record{
		Identity:           bound,
		TransitionType:     transition,
		PriorState:         view.Latest.State,
		State:              state,
		ExecutionAttempt:   view.Latest.ExecutionAttempt,
		ExecutionCount:     view.Latest.ExecutionCount,
		RecoveryOwner:      owner,
		RecoveryGeneration: recoveryGeneration,
		FencingGeneration:  view.FencingGeneration,
		CounterGeneration:  view.CounterGeneration,
		EvidenceAssurance:  AssuranceModelOnly,
	}
}

func (j *InMemoryJournal) issueExecutionAuthorizationLocked(view *OperationView, identity OperationIdentity, owner string, recoveryGeneration, fencingGeneration, executionAttempt uint64, retryAuthorizationID string) (ExecutionAuthorization, error) {
	if j.nextAuthorizationID == math.MaxUint64 {
		return ExecutionAuthorization{}, ErrSequenceExhausted
	}
	j.nextAuthorizationID++
	auth := ExecutionAuthorization{
		AuthorizationID:      fmt.Sprintf("exec-auth-%s-%d", identity.OperationID, j.nextAuthorizationID),
		AttemptID:            identity.AttemptID,
		ProtocolEpoch:        identity.ProtocolEpoch,
		OperationID:          identity.OperationID,
		ExternalEffectID:     identity.ExternalEffectID,
		EffectFingerprint:    identity.EffectFingerprint,
		ExecutionAttempt:     executionAttempt,
		Owner:                owner,
		RecoveryGeneration:   recoveryGeneration,
		FencingGeneration:    fencingGeneration,
		RetryAuthorizationID: retryAuthorizationID,
		journal:              j,
	}
	if _, exists := j.executionAuthorizations[auth.AuthorizationID]; exists {
		return ExecutionAuthorization{}, ErrJournalCorrupt
	}
	j.executionAuthorizations[auth.AuthorizationID] = auth
	view.ExecutionAuthorizations[auth.AuthorizationID] = auth
	return auth, nil
}

// verifyExecutionAuthorization is called by FakeEffectExecutor at invocation.
// It validates the authorization against live journal authority and consumes it
// atomically. It locks only mu because the outer journal-owned execution
// admission transaction holds opMu across authorization issuance, EFFECT_STARTED,
// and invocation.
func (j *InMemoryJournal) verifyExecutionAuthorization(auth ExecutionAuthorization) error {
	if auth.journal != j {
		return ErrExecutionAuthorizationInvalid
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.corrupt {
		return ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return ErrRollbackDetected
	}
	issued, ok := j.executionAuthorizations[auth.AuthorizationID]
	if !ok || !sameExecutionAuthorizationBinding(auth, issued) {
		return ErrExecutionAuthorizationInvalid
	}
	if issued.Consumed || auth.Consumed {
		return ErrExecutionAuthorizationReplay
	}
	view, ok := j.operations[auth.OperationID]
	if !ok {
		return ErrOperationNotFound
	}
	if view.Lease.RecoveryOwner != auth.Owner || view.Lease.RecoveryGeneration != auth.RecoveryGeneration {
		return ErrStaleOwner
	}
	if view.FencingGeneration != auth.FencingGeneration || view.Identity.FencingGeneration != auth.FencingGeneration {
		return ErrStaleFencing
	}
	baseIdentity := view.Identity.Copy()
	baseIdentity.FencingGeneration = 0
	if baseIdentity.AttemptID != auth.AttemptID || baseIdentity.ProtocolEpoch != auth.ProtocolEpoch || baseIdentity.OperationID != auth.OperationID || baseIdentity.ExternalEffectID != auth.ExternalEffectID || baseIdentity.EffectFingerprint != auth.EffectFingerprint {
		return ErrExecutionAuthorizationInvalid
	}
	if view.Latest.State != StateEffectStarted || view.Latest.ExecutionAttempt != auth.ExecutionAttempt || view.Latest.ExecutionAuthorizationID != auth.AuthorizationID || view.Latest.Identity.FencingGeneration != auth.FencingGeneration {
		return ErrExecutionAuthorizationInvalid
	}
	if auth.RetryAuthorizationID != "" {
		retry, ok := j.retryAuthorizations[auth.RetryAuthorizationID]
		if !ok || !retry.Consumed || retry.ConsumedByExecutionAuthorizationID != auth.AuthorizationID || retry.ExecutionAttempt != auth.ExecutionAttempt || retry.AttemptID != auth.AttemptID || retry.ProtocolEpoch != auth.ProtocolEpoch || retry.OperationID != auth.OperationID || retry.ExternalEffectID != auth.ExternalEffectID || retry.EffectFingerprint != auth.EffectFingerprint || retry.Owner != auth.Owner || retry.RecoveryGeneration != auth.RecoveryGeneration || retry.FencingGeneration != auth.FencingGeneration {
			return ErrRetryUnauthorized
		}
	}
	issued.Consumed = true
	issued.InvocationStarted = true
	j.executionAuthorizations[issued.AuthorizationID] = issued
	view.ExecutionAuthorizations[issued.AuthorizationID] = issued
	return nil
}

func (j *InMemoryJournal) validateTransitionAuthorizationLocked(view *OperationView, record Record) error {
	switch record.State {
	case StateTPMAdvancementRequested, StateTPMAdvancementConfirmed:
		if !j.trustedTransition {
			return ErrCounterRequestConflict
		}
		if record.CounterRequestID == "" {
			return ErrCounterRequestConflict
		}
		req, ok := j.counterRequests[record.CounterRequestID]
		if !ok {
			return ErrCounterRequestConflict
		}
		if req.AttemptID != record.Identity.AttemptID || req.ProtocolEpoch != record.Identity.ProtocolEpoch || req.OperationID != record.Identity.OperationID || req.ExternalEffectID != record.Identity.ExternalEffectID || req.EffectFingerprint != record.Identity.EffectFingerprint {
			return ErrCounterRequestConflict
		}
		if req.Owner != record.RecoveryOwner || req.RecoveryGeneration != record.RecoveryGeneration {
			return ErrStaleOwner
		}
		if req.FencingGeneration != record.FencingGeneration {
			return ErrStaleFencing
		}
		if record.State == StateTPMAdvancementRequested {
			if req.State != CounterAdvancementRequested {
				return ErrCounterRequestConflict
			}
		} else {
			if record.CounterGeneration != req.RequestedGeneration {
				return ErrCounterMismatch
			}
			if req.ObservedGeneration != req.RequestedGeneration {
				return ErrCounterRequestConflict
			}
			switch req.State {
			case CounterAdvancementRequested, CounterAdvancementLostAck, CounterReconciliationRequired:
			default:
				return ErrCounterRequestConflict
			}
		}
	case StateEffectAuthorized, StateEffectStarted:
		if !j.trustedTransition || record.ExecutionAuthorizationID == "" {
			return ErrExecutionAuthorizationInvalid
		}
		auth, ok := j.executionAuthorizations[record.ExecutionAuthorizationID]
		if !ok || auth.journal != j {
			return ErrExecutionAuthorizationInvalid
		}
		if auth.AttemptID != record.Identity.AttemptID || auth.ProtocolEpoch != record.Identity.ProtocolEpoch || auth.OperationID != record.Identity.OperationID || auth.ExternalEffectID != record.Identity.ExternalEffectID || auth.EffectFingerprint != record.Identity.EffectFingerprint || auth.ExecutionAttempt != record.ExecutionAttempt {
			return ErrExecutionAuthorizationInvalid
		}
		if auth.Owner != record.RecoveryOwner || auth.RecoveryGeneration != record.RecoveryGeneration {
			return ErrStaleOwner
		}
		if auth.FencingGeneration != record.FencingGeneration {
			return ErrStaleFencing
		}
		if auth.RetryAuthorizationID != record.RetryAuthorizationID {
			return ErrExecutionAuthorizationInvalid
		}
		if auth.Consumed {
			return ErrExecutionAuthorizationReplay
		}
		if record.State == StateEffectStarted {
			if view.Latest.State != StateEffectAuthorized || view.Latest.ExecutionAuthorizationID != auth.AuthorizationID || view.Latest.ExecutionAttempt != auth.ExecutionAttempt {
				return ErrExecutionAuthorizationInvalid
			}
		}
	case StateEffectObserved, StateCompletionDurable:
		if !j.trustedTransition {
			return ErrExecutionAuthorizationInvalid
		}
	case StateAbsenceProven:
		if !j.trustedTransition || record.RetryAuthorizationID == "" {
			return ErrRetryUnauthorized
		}
		retry, ok := j.retryAuthorizations[record.RetryAuthorizationID]
		if !ok {
			return ErrRetryUnauthorized
		}
		if retry.AttemptID != record.Identity.AttemptID || retry.ProtocolEpoch != record.Identity.ProtocolEpoch || retry.OperationID != record.Identity.OperationID || retry.ExternalEffectID != record.Identity.ExternalEffectID || retry.EffectFingerprint != record.Identity.EffectFingerprint {
			return ErrRetryUnauthorized
		}
		if retry.Owner != record.RecoveryOwner || retry.RecoveryGeneration != record.RecoveryGeneration {
			return ErrStaleOwner
		}
		if retry.FencingGeneration != record.FencingGeneration {
			return ErrStaleFencing
		}
		if retry.ExecutionAttempt != record.ExecutionAttempt || retry.EvidenceID != record.EvidenceID || retry.EvidenceDigest != record.EvidenceDigest || retry.Consumed {
			return ErrRetryUnauthorized
		}
	}
	return nil
}

func counterRequestDigestValue(identity OperationIdentity, expected, requested uint64) string {
	s := fmt.Sprintf("counter|%s|%d|%d|%d|%s", identity.OperationID, uint64(identity.ProtocolEpoch), expected, requested, identity.EffectFingerprint)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

var _ = ErrCounterRequestUnresolved
