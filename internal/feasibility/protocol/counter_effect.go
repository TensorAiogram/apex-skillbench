package protocol

import "sync"

type CounterFault string

const (
	CounterSuccess              CounterFault = "success"
	CounterFailBeforeIncrement  CounterFault = "fail_before"
	CounterLostAck              CounterFault = "lost_ack"
	CounterUnavailableReadback  CounterFault = "unavailable_readback"
	CounterUnexpectedGeneration CounterFault = "unexpected_generation"
	CounterReset                CounterFault = "reset"
)

type FakeMonotonicCounter struct {
	mu                 sync.Mutex
	generation         uint64
	fault              CounterFault
	outstandingRequest uint64
	advanceCalls       uint64
}

func NewFakeMonotonicCounter(generation uint64) *FakeMonotonicCounter {
	return &FakeMonotonicCounter{generation: generation, fault: CounterSuccess}
}
func (c *FakeMonotonicCounter) SetFault(f CounterFault) { c.mu.Lock(); c.fault = f; c.mu.Unlock() }
func (c *FakeMonotonicCounter) Read() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.fault {
	case CounterUnavailableReadback:
		return 0, ErrCounterUnavailable
	case CounterReset:
		return c.generation, ErrResetDetected
	case CounterUnexpectedGeneration:
		return c.generation + 2, ErrCounterUnexpected
	default:
		return c.generation, nil
	}
}
func (c *FakeMonotonicCounter) AdvanceFrom(expected, requested uint64) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fault == CounterFailBeforeIncrement {
		return c.generation, ErrCounterUnavailable
	}
	if c.fault == CounterReset {
		c.generation = 0
		c.outstandingRequest = 0
		return 0, ErrResetDetected
	}
	if c.fault == CounterUnexpectedGeneration {
		return c.generation, ErrCounterUnexpected
	}
	if c.generation != expected {
		if c.generation < expected {
			return c.generation, ErrResetDetected
		}
		return c.generation, ErrCounterMismatch
	}
	if requested != expected+1 {
		return c.generation, ErrCounterUnexpected
	}
	if c.outstandingRequest != 0 {
		return c.generation, ErrCounterUnexpected
	}
	c.advanceCalls++
	c.generation = requested
	if c.fault == CounterLostAck {
		c.outstandingRequest = requested
		return c.generation, ErrCounterUnavailable
	}
	c.outstandingRequest = 0
	return c.generation, nil
}
func (c *FakeMonotonicCounter) OutstandingRequest() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outstandingRequest
}
func (c *FakeMonotonicCounter) ReadValue() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}
func (c *FakeMonotonicCounter) AdvanceCalls() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.advanceCalls
}
func (c *FakeMonotonicCounter) Advance(requested uint64) (uint64, error) {
	c.mu.Lock()
	expected := c.generation
	c.mu.Unlock()
	return c.AdvanceFrom(expected, requested)
}

type EffectFault string

const (
	FaultEffectNone                 EffectFault = "none"
	FaultEffectSucceeded            EffectFault = "succeeded"
	FaultEffectSucceededAckLost     EffectFault = "succeeded_ack_lost"
	FaultEffectPartial              EffectFault = "partial"
	FaultEffectObservationAmbiguous EffectFault = "observation_ambiguous"
	FaultEffectAbsent               EffectFault = "absent"
	FaultEffectFailBefore           EffectFault = "fail_before"
)

type EffectEntry struct {
	Identity          OperationIdentity
	AuthorizedAttempt uint64
	ExecutionAttempt  uint64
	ExecutionCount    uint64
	Outcome           EffectStatus
	Evidence          Evidence
}

type FakeEffectExecutor struct {
	mu                sync.Mutex
	journal           *InMemoryJournal
	fault             EffectFault
	effects           map[string]*EffectEntry
	invocations       uint64
	lastAuthorization ExecutionAuthorization
	hasLast           bool
}

func NewFakeEffectExecutor() *FakeEffectExecutor {
	return &FakeEffectExecutor{fault: FaultEffectNone, effects: make(map[string]*EffectEntry)}
}

func NewFakeEffectExecutorWithJournal(j *InMemoryJournal) *FakeEffectExecutor {
	e := NewFakeEffectExecutor()
	e.BindJournal(j)
	return e
}

// BindJournal attaches the in-memory journal authority used to verify execution
// authorizations. The binding is immutable once set.
func (e *FakeEffectExecutor) BindJournal(j *InMemoryJournal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.journal = j
}

func (e *FakeEffectExecutor) bindJournal(j *InMemoryJournal) { e.BindJournal(j) }

func (e *FakeEffectExecutor) SetFault(f EffectFault) { e.mu.Lock(); e.fault = f; e.mu.Unlock() }
func (e *FakeEffectExecutor) InvocationCount() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.invocations
}
func (e *FakeEffectExecutor) ExecutionCount(externalEffectID string) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if x := e.effects[externalEffectID]; x != nil {
		return x.ExecutionCount
	}
	return 0
}

func (e *FakeEffectExecutor) LastAuthorization() (ExecutionAuthorization, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastAuthorization, e.hasLast
}

func (e *FakeEffectExecutor) Execute(auth ExecutionAuthorization) (EffectStatus, error) {
	e.mu.Lock()
	journal := e.journal
	e.mu.Unlock()
	if journal == nil || auth.journal != journal {
		return EffectNone, ErrExecutionAuthorizationInvalid
	}
	// Verification against journal authority is performed at invocation time,
	// before the fake effect is recorded or any invocation is counted.
	if err := journal.verifyExecutionAuthorization(auth); err != nil {
		return EffectNone, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	identity := OperationIdentity{AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint}
	entry, ok := e.effects[auth.ExternalEffectID]
	if !ok {
		entry = &EffectEntry{Identity: identity, AuthorizedAttempt: auth.ExecutionAttempt, ExecutionAttempt: auth.ExecutionAttempt, Outcome: EffectNone}
		e.effects[auth.ExternalEffectID] = entry
	} else {
		if entry.Identity.AttemptID != auth.AttemptID || entry.Identity.ProtocolEpoch != auth.ProtocolEpoch || entry.Identity.OperationID != auth.OperationID || entry.Identity.ExternalEffectID != auth.ExternalEffectID || entry.Identity.EffectFingerprint != auth.EffectFingerprint {
			return EffectNone, ErrIdentityConflict
		}
		if auth.ExecutionAttempt < entry.ExecutionAttempt || auth.ExecutionAttempt > entry.AuthorizedAttempt+1 {
			return EffectNone, ErrRetryUnauthorized
		}
		if auth.ExecutionAttempt == entry.AuthorizedAttempt {
			if entry.ExecutionCount != 0 {
				return EffectNone, ErrExternalEffectRepeated
			}
		} else if auth.ExecutionAttempt != entry.AuthorizedAttempt+1 {
			return EffectNone, ErrRetryUnauthorized
		}
		entry.AuthorizedAttempt = auth.ExecutionAttempt
	}
	entry.ExecutionAttempt = auth.ExecutionAttempt
	entry.ExecutionCount++
	entry.Outcome = EffectNone
	e.invocations++
	e.lastAuthorization = auth
	e.hasLast = true
	switch e.fault {
	case FaultEffectFailBefore:
		entry.Evidence = Evidence{EvidenceID: "model-effect-fail-before", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationUnavailable, Result: "fail-before", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-fail-before"}
		return EffectPartial, ErrEffectAmbiguous
	case FaultEffectSucceeded:
		entry.Outcome = EffectSucceeded
		entry.Evidence = Evidence{EvidenceID: "model-effect-success", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationEffectPresent, Result: "present", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-success"}
		return EffectSucceeded, nil
	case FaultEffectSucceededAckLost:
		entry.Outcome = EffectAmbiguous
		entry.Evidence = Evidence{EvidenceID: "model-effect-ack-lost", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationConflicting, Result: "acknowledgment-lost", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-ack-lost"}
		return EffectAmbiguous, ErrEffectAmbiguous
	case FaultEffectPartial:
		entry.Outcome = EffectPartial
		entry.Evidence = Evidence{EvidenceID: "model-effect-partial", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationUnavailable, Result: "partial", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-partial"}
		return EffectPartial, nil
	case FaultEffectObservationAmbiguous:
		entry.Outcome = EffectAmbiguous
		entry.Evidence = Evidence{EvidenceID: "model-effect-unknown", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationEffectUnknown, Result: "unknown", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-unknown"}
		return EffectAmbiguous, nil
	case FaultEffectAbsent:
		entry.Outcome = EffectAbsent
		entry.Evidence = Evidence{EvidenceID: "model-effect-absent", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationEffectAbsent, Result: "absent", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-absent"}
		return EffectAbsent, nil
	default:
		entry.Evidence = Evidence{EvidenceID: "model-effect-none", AttemptID: auth.AttemptID, ProtocolEpoch: auth.ProtocolEpoch, OperationID: auth.OperationID, ExternalEffectID: auth.ExternalEffectID, EffectFingerprint: auth.EffectFingerprint, ExecutionAttempt: auth.ExecutionAttempt, ObserverID: "fake-executor", ObservationType: ObservationUnavailable, Result: "none", Assurance: AssuranceModelOnly, EvidenceDigest: "model-effect-none"}
		return EffectNone, nil
	}
}

func (e *FakeEffectExecutor) Observe(obs EffectObservation) (EffectStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.effects[obs.ExternalEffectID]
	if !ok {
		return EffectUnknown, nil
	}
	if entry.Identity.AttemptID != obs.AttemptID || entry.Identity.ProtocolEpoch != obs.ProtocolEpoch || entry.Identity.OperationID != obs.OperationID || entry.Identity.EffectFingerprint != obs.EffectFingerprint || entry.ExecutionAttempt != obs.ExecutionAttempt {
		return EffectAmbiguous, ErrEffectAmbiguous
	}
	return entry.Outcome, nil
}
