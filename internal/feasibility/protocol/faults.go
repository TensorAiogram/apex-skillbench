package protocol

import (
	"fmt"
	"math"
	"sync"
)

type MonotonicCounter interface {
	Read() (uint64, error)
	AdvanceFrom(uint64, uint64) (uint64, error)
}

type EffectStatus string

const (
	EffectNone      EffectStatus = "none"
	EffectPending   EffectStatus = "pending"
	EffectSucceeded EffectStatus = "succeeded"
	EffectPartial   EffectStatus = "partial"
	EffectAmbiguous EffectStatus = "ambiguous"
	EffectUnknown   EffectStatus = "unknown"
	EffectAbsent    EffectStatus = "absent"
)

type EffectObservation struct {
	AttemptID         string
	ProtocolEpoch     ProtocolEpoch
	ExternalEffectID  string
	OperationID       string
	EffectFingerprint string
	EvidenceDigest    string
	ExecutionAttempt  uint64
	Status            EffectStatus
}

type EffectExecutor interface {
	Execute(ExecutionAuthorization) (EffectStatus, error)
	Observe(EffectObservation) (EffectStatus, error)
}

type CreationRequest struct {
	Identity OperationIdentity
	Lease    Lease
}

type JournalStore interface {
	CreateOperation(OperationIdentity, Lease) (Record, error)
	CreateOperationWithIntent(CreationRequest) (Record, error)
	AppendTransition(Record) (Record, error)
	Lookup(string) (OperationView, bool, error)
	History(string) ([]Record, error)
	CloneSnapshot() JournalSnapshot
	RollbackToSequence(uint64) error
	Takeover(string, string, uint64, uint64, string) (Lease, error)
}

type CounterRequestState string

const (
	CounterRequestCreated         CounterRequestState = "COUNTER_REQUEST_CREATED"
	CounterAdvancementRequested   CounterRequestState = "COUNTER_ADVANCEMENT_REQUESTED"
	CounterAdvancementConfirmed   CounterRequestState = "COUNTER_ADVANCEMENT_CONFIRMED"
	CounterAdvancementLostAck     CounterRequestState = "COUNTER_ADVANCEMENT_LOST_ACK"
	CounterAdvancementFailed      CounterRequestState = "COUNTER_ADVANCEMENT_FAILED"
	CounterResetDetected          CounterRequestState = "COUNTER_RESET_DETECTED"
	CounterReconciliationRequired CounterRequestState = "COUNTER_RECONCILIATION_REQUIRED"
)

type CounterRequest struct {
	CounterRequestID, AttemptID, OperationID, EffectFingerprint, RequestDigest string
	ProtocolEpoch                                                              ProtocolEpoch
	ExternalEffectID                                                           string
	ExpectedGeneration, RequestedGeneration, ObservedGeneration                uint64
	Owner                                                                      string
	RecoveryGeneration                                                         uint64
	FencingGeneration                                                          uint64
	State                                                                      CounterRequestState
	JournalSequence                                                            uint64
}

type EffectLedgerEntry struct {
	Identity            OperationIdentity
	AuthorizedAttempt   uint64
	ActualAttempt       uint64
	ExecutionCount      uint64
	Status              EffectStatus
	AuthorizationRecord string
	AuthorizationID     string
	InvocationStarted   bool
	EffectObserved      bool
	Committed           bool
	Evidence            Evidence
}

type ReconciliationBudget struct {
	Maximum, Current uint64
}

type RollbackRange struct{ Start, End uint64 }

type RollbackStatus string

const (
	RollbackNone           RollbackStatus = "NONE"
	RollbackDetectedStatus RollbackStatus = "DETECTED"
)

type RollbackReport struct {
	Status                                                                          RollbackStatus
	HighestObserved, CurrentlyObserved, Target                                      uint64
	PreviousDigest, CurrentDigest, AnchorIdentity, AnchorAssurance, DetectionReason string
	MissingRanges                                                                   []RollbackRange
	AffectedOperationIDs                                                            []string
	AnchorMismatch                                                                  bool
	Corrupted                                                                       bool
}

type LeaseTakeoverEvent struct {
	TakeoverID, AttemptID, ProtocolEpochText, OperationID, PreviousOwner, NewOwner, TakeoverReason                      string
	PreviousRecoveryGeneration, NewRecoveryGeneration, PreviousFencingGeneration, NewFencingGeneration, JournalSequence uint64
	PreviousDigest, EventDigest                                                                                         string
}

type JournalSnapshot struct {
	History                 []Record
	HighestSequence         uint64
	Rollback                RollbackReport
	Takeovers               []LeaseTakeoverEvent
	CounterRequests         map[string]CounterRequest
	EffectLedger            map[string]EffectLedgerEntry
	RetryAuthorizations     map[string]RetryAuthorization
	ExecutionAuthorizations map[string]ExecutionAuthorization
	Corrupted               bool
}

type OperationView struct {
	Identity                   OperationIdentity
	Lease                      Lease
	FencingGeneration          uint64
	CounterGeneration          uint64
	OutstandingCounterRequest  bool
	OutstandingEffectID        string
	Latest                     Record
	History                    []Record
	CounterRequests            map[string]CounterRequest
	EffectLedger               map[string]EffectLedgerEntry
	ReconciliationBudget       ReconciliationBudget
	Rollback                   RollbackReport
	RetryAuthorization         *Record
	RetryAuthorizationID       string
	RetryAuthorizationConsumed bool
	RetryAuthorizations        map[string]RetryAuthorization
	ExecutionAuthorizations    map[string]ExecutionAuthorization
	AuthorizedExecutionAttempt uint64
}

type JournalFailureBoundary string

const (
	FailureBeforePrepared          JournalFailureBoundary = "before_prepared"
	FailureAfterPrepared           JournalFailureBoundary = "after_prepared"
	FailureBeforeIntent            JournalFailureBoundary = "before_intent"
	FailureDuringDigest            JournalFailureBoundary = "during_digest"
	FailureBeforePublication       JournalFailureBoundary = "before_publication"
	FailureAfterExecutionAdmission JournalFailureBoundary = "after_execution_admission"
	FailureAfterEffectInvocation   JournalFailureBoundary = "after_effect_invocation"
	FailureAfterEffectObserved     JournalFailureBoundary = "after_effect_observed"
	FailureAfterCounterRequested   JournalFailureBoundary = "after_counter_requested"
)

type InMemoryJournal struct {
	// opMu serializes conflicting journal-owned operations (execution
	// admission+invocation, takeover, retry authorization, counter lifecycle,
	// recovery and rollback). mu protects in-memory state maps. Lock order is
	// always opMu -> mu; external callbacks are invoked with opMu held and mu
	// released.
	opMu                    sync.Mutex
	mu                      sync.Mutex
	operations              map[string]*OperationView
	history                 []Record
	highest                 uint64
	corrupt                 bool
	rollbackRequested       bool
	rollbackSequence        uint64
	rollback                RollbackReport
	takeovers               []LeaseTakeoverEvent
	counterRequests         map[string]CounterRequest
	effectLedger            map[string]EffectLedgerEntry
	retryAuthorizations     map[string]RetryAuthorization
	executionAuthorizations map[string]ExecutionAuthorization
	nextAuthorizationID     uint64
	failureBoundary         JournalFailureBoundary
	hooks                   journalHooks
	trustedTransition       bool
}

func NewInMemoryJournal() *InMemoryJournal {
	return &InMemoryJournal{
		operations:              make(map[string]*OperationView),
		counterRequests:         make(map[string]CounterRequest),
		effectLedger:            make(map[string]EffectLedgerEntry),
		retryAuthorizations:     make(map[string]RetryAuthorization),
		executionAuthorizations: make(map[string]ExecutionAuthorization),
		rollback:                RollbackReport{Status: RollbackNone},
	}
}
func (j *InMemoryJournal) SetCorrupt(v bool) {
	j.mu.Lock()
	j.corrupt = v
	j.rollback.Corrupted = v
	j.mu.Unlock()
}
func (j *InMemoryJournal) SetFailureBoundary(b JournalFailureBoundary) {
	j.mu.Lock()
	j.failureBoundary = b
	j.mu.Unlock()
}
func (j *InMemoryJournal) Sequence() uint64 { j.mu.Lock(); defer j.mu.Unlock(); return j.highest }

func cloneRecords(in []Record) []Record {
	if in == nil {
		return nil
	}
	out := append([]Record(nil), in...)
	return out
}

func cloneOperationView(v *OperationView) OperationView {
	copyView := *v
	copyView.History = cloneRecords(v.History)
	copyView.CounterRequests = make(map[string]CounterRequest, len(v.CounterRequests))
	for k, x := range v.CounterRequests {
		copyView.CounterRequests[k] = x
	}
	copyView.EffectLedger = make(map[string]EffectLedgerEntry, len(v.EffectLedger))
	for k, x := range v.EffectLedger {
		copyView.EffectLedger[k] = x
	}
	copyView.RetryAuthorizations = make(map[string]RetryAuthorization, len(v.RetryAuthorizations))
	for k, x := range v.RetryAuthorizations {
		copyView.RetryAuthorizations[k] = x
	}
	copyView.ExecutionAuthorizations = make(map[string]ExecutionAuthorization, len(v.ExecutionAuthorizations))
	for k, x := range v.ExecutionAuthorizations {
		copyView.ExecutionAuthorizations[k] = x
	}
	copyView.Rollback = v.Rollback
	copyView.Rollback.MissingRanges = append([]RollbackRange(nil), v.Rollback.MissingRanges...)
	copyView.Rollback.AffectedOperationIDs = append([]string(nil), v.Rollback.AffectedOperationIDs...)
	if v.RetryAuthorization != nil {
		r := *v.RetryAuthorization
		copyView.RetryAuthorization = &r
	}
	return copyView
}

func (j *InMemoryJournal) CreateOperation(identity OperationIdentity, lease Lease) (Record, error) {
	return j.CreateOperationWithIntent(CreationRequest{Identity: identity, Lease: lease})
}

func (j *InMemoryJournal) CreateOperationWithIntent(req CreationRequest) (Record, error) {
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
	if err := req.Identity.Validate(); err != nil {
		return Record{}, err
	}
	if err := req.Lease.Validate(); err != nil {
		return Record{}, err
	}
	if req.Identity.FencingGeneration == 0 {
		return Record{}, ErrStaleFencing
	}
	if existing, ok := j.operations[req.Identity.OperationID]; ok {
		if existing.Identity == req.Identity && existing.Lease == req.Lease {
			return existing.Latest, ErrDuplicateRecord
		}
		return Record{}, ErrIdentityConflict
	}
	if j.failureBoundary == FailureBeforePrepared {
		return Record{}, ErrJournalCorrupt
	}
	if j.highest == math.MaxUint64 || j.highest+1 == math.MaxUint64 {
		return Record{}, ErrSequenceExhausted
	}

	prepared := Record{Identity: req.Identity.Copy(), TransitionType: TransitionOperationCreated, PriorState: "", State: StatePrepared, ExecutionAttempt: 1, ExecutionCount: 0, RecoveryOwner: req.Lease.RecoveryOwner, RecoveryGeneration: req.Lease.RecoveryGeneration, FencingGeneration: req.Identity.FencingGeneration, EvidenceDigest: req.Identity.Digest(), EvidenceAssurance: AssuranceModelOnly}
	prepared.JournalSequence = j.highest + 1
	prepared.PreviousDigest = j.currentDigestLocked()
	prepared.RecordDigest = prepared.Digest()
	if j.failureBoundary == FailureAfterPrepared || j.failureBoundary == FailureBeforeIntent {
		return Record{}, ErrJournalCorrupt
	}
	if j.highest+2 > math.MaxUint64 {
		return Record{}, ErrSequenceExhausted
	}

	intent := prepared
	intent.TransitionType = TransitionIntentDurable
	intent.PriorState = StatePrepared
	intent.State = StateIntentDurable
	intent.JournalSequence = j.highest + 2
	intent.PreviousDigest = prepared.RecordDigest
	intent.RecordDigest = intent.Digest()
	if j.failureBoundary == FailureDuringDigest || j.failureBoundary == FailureBeforePublication {
		return Record{}, ErrJournalCorrupt
	}

	view := &OperationView{Identity: req.Identity.Copy(), Lease: req.Lease, FencingGeneration: req.Identity.FencingGeneration, CounterGeneration: 0, Latest: intent, History: []Record{prepared, intent}, CounterRequests: make(map[string]CounterRequest), EffectLedger: make(map[string]EffectLedgerEntry), RetryAuthorizations: make(map[string]RetryAuthorization), ExecutionAuthorizations: make(map[string]ExecutionAuthorization), ReconciliationBudget: ReconciliationBudget{Maximum: 3, Current: 0}}
	j.operations[req.Identity.OperationID] = view
	j.highest = intent.JournalSequence
	j.history = append(j.history, prepared, intent)
	j.failureBoundary = ""
	return intent, nil
}

func (j *InMemoryJournal) currentDigestLocked() string {
	if len(j.history) == 0 {
		return ""
	}
	return j.history[len(j.history)-1].RecordDigest
}

func transitionTypeForState(state State) (TransitionType, bool) {
	switch state {
	case StateIntentDurable:
		return TransitionIntentDurable, true
	case StateTPMAdvancementRequested:
		return TransitionCounterAdvancementRequested, true
	case StateTPMAdvancementConfirmed:
		return TransitionCounterAdvancementConfirmed, true
	case StateEffectAuthorized:
		return TransitionEffectAuthorized, true
	case StateEffectStarted:
		return TransitionEffectStarted, true
	case StateEffectObserved:
		return TransitionEffectObserved, true
	case StateAbsenceProven:
		return TransitionRetryAuthorized, true
	case StateReconciliationRequired:
		return TransitionReconciliationRequired, true
	case StateCompletionDurable:
		return TransitionCompletionDurable, true
	case StateQuarantined:
		return TransitionQuarantined, true
	default:
		return "", false
	}
}

func sameTransitionPayload(a, b Record) bool {
	if a.Identity != b.Identity || a.TransitionType != b.TransitionType || a.PriorState != b.PriorState || a.State != b.State || a.ExecutionAttempt != b.ExecutionAttempt || a.ExecutionCount != b.ExecutionCount {
		return false
	}
	if a.RecoveryOwner != b.RecoveryOwner || a.RecoveryGeneration != b.RecoveryGeneration || a.FencingGeneration != b.FencingGeneration || a.CounterGeneration != b.CounterGeneration {
		return false
	}
	if a.CounterRequestID != b.CounterRequestID || a.EvidenceID != b.EvidenceID || a.EvidenceDigest != b.EvidenceDigest || a.EvidenceAssurance != b.EvidenceAssurance || a.ObservationType != b.ObservationType {
		return false
	}
	if a.ExecutionAuthorizationID != b.ExecutionAuthorizationID || a.RetryAuthorizationID != b.RetryAuthorizationID {
		return false
	}
	if a.TakeoverID != b.TakeoverID || a.PreviousOwner != b.PreviousOwner || a.PreviousRecoveryGeneration != b.PreviousRecoveryGeneration || a.PreviousFencingGeneration != b.PreviousFencingGeneration {
		return false
	}
	return a.Evidence == b.Evidence
}

func (j *InMemoryJournal) AppendTransition(record Record) (Record, error) {
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.appendTransitionLocked(record)
}

// appendOwnedTransitionLocked is used only by journal-owned transactions. It
// marks sensitive transitions as issued by the journal itself so a direct
// AppendTransition call cannot bypass counter, authorization, observation, or
// completion transaction rules.
func (j *InMemoryJournal) appendOwnedTransitionLocked(record Record) (Record, error) {
	if j.trustedTransition {
		return j.appendTransitionLocked(record)
	}
	j.trustedTransition = true
	defer func() { j.trustedTransition = false }()
	return j.appendTransitionLocked(record)
}

// findDuplicateRecordLocked is the single duplicate detector shared by all
// canonical publication paths. A signed candidate only matches a stored record
// when both canonical digest and payload match; an unsigned candidate matches
// by canonical payload.
func findDuplicateRecordLocked(view *OperationView, candidate Record) (Record, bool) {
	for _, existing := range view.History {
		if candidate.RecordDigest != "" {
			if existing.RecordDigest == candidate.RecordDigest && sameTransitionPayload(existing, candidate) {
				return existing, true
			}
			continue
		}
		if sameTransitionPayload(existing, candidate) {
			return existing, true
		}
	}
	return Record{}, false
}

func (j *InMemoryJournal) canonicalNextRecordLocked(view *OperationView, candidate Record) (Record, error) {
	if j.highest == math.MaxUint64 {
		return Record{}, ErrSequenceExhausted
	}
	next := candidate.CopyForJournal()
	if next.PriorState == "" {
		next.PriorState = view.Latest.State
	}
	next.JournalSequence = j.highest + 1
	next.PreviousDigest = view.Latest.RecordDigest
	next.RecordDigest = next.Digest()
	return next, nil
}

// publishCanonicalRecordLocked is the single publication path for canonical
// journal records (ordinary transitions and lease takeover). It owns duplicate
// handling, sequence overflow rejection, previous-digest derivation, canonical
// digest calculation, history append, and latest-view publication. Callers
// validate domain preconditions while holding opMu and mu and may apply atomic
// domain state updates in apply, which runs only after all failure checks pass.
func (j *InMemoryJournal) publishCanonicalRecordLocked(view *OperationView, candidate Record, apply func(Record)) (Record, error) {
	if existing, ok := findDuplicateRecordLocked(view, candidate); ok {
		return existing, ErrDuplicateRecord
	}
	next, err := j.canonicalNextRecordLocked(view, candidate)
	if err != nil {
		return Record{}, err
	}
	// Check again against the canonicalized payload so unsigned exact duplicates
	// are recognized before any history mutation.
	if existing, ok := findDuplicateRecordLocked(view, next); ok {
		return existing, ErrDuplicateRecord
	}
	view.History = append(view.History, next)
	view.Latest = next
	j.highest = next.JournalSequence
	j.history = append(j.history, next)
	if apply != nil {
		apply(next)
	}
	return next, nil
}

// appendTransitionLocked publishes an ordinary protocol transition through the
// shared canonical publication path. Callers must hold opMu and mu. The
// journal, not the caller, is the sole authority for PriorState, sequence,
// previous digest, and record digest.
func (j *InMemoryJournal) appendTransitionLocked(record Record) (Record, error) {
	if j.corrupt {
		return Record{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return Record{}, ErrRollbackDetected
	}
	view, ok := j.operations[record.Identity.OperationID]
	if !ok {
		if record.Identity.OperationID == "" {
			if err := record.Validate(); err != nil {
				return Record{}, err
			}
		}
		return Record{}, ErrOperationNotFound
	}
	if record.RecordDigest != "" {
		if existing, ok := findDuplicateRecordLocked(view, record); ok {
			return existing, ErrDuplicateRecord
		}
	}
	canonicalPrior := view.Latest.State
	// Only the journal determines PriorState. A caller-supplied non-empty value
	// that disagrees with journal authority is rejected; an empty value is
	// derived from the journal rather than trusted.
	if record.PriorState != "" && record.PriorState != canonicalPrior {
		return Record{}, ErrPriorStateConflict
	}
	record.PriorState = canonicalPrior
	if record.TransitionType == "" {
		if inferred, ok := transitionTypeForState(record.State); ok {
			record.TransitionType = inferred
		}
	}
	expectedType, ok := transitionTypeForState(record.State)
	if !ok || record.TransitionType != expectedType {
		return Record{}, ErrInvalidTransition
	}
	if record.FencingGeneration == 0 {
		record.FencingGeneration = record.Identity.FencingGeneration
	}
	if record.EvidenceAssurance == "" {
		record.EvidenceAssurance = AssuranceModelOnly
	}
	if err := record.Validate(); err != nil {
		return Record{}, err
	}
	if record.FencingGeneration != view.FencingGeneration || record.Identity.FencingGeneration != view.FencingGeneration {
		return Record{}, ErrStaleFencing
	}
	baseIdentity := view.Identity.Copy()
	baseIdentity.FencingGeneration = view.FencingGeneration
	if record.Identity != baseIdentity {
		return Record{}, ErrIdentityConflict
	}
	if record.RecoveryOwner != view.Lease.RecoveryOwner || record.RecoveryGeneration != view.Lease.RecoveryGeneration {
		return Record{}, ErrStaleOwner
	}
	if record.RecordDigest != "" {
		canonical, err := j.canonicalNextRecordLocked(view, record)
		if err != nil {
			return Record{}, err
		}
		if record.PreviousDigest != canonical.PreviousDigest {
			return Record{}, ErrPreviousDigestMismatch
		}
		if record.JournalSequence != 0 && record.JournalSequence != canonical.JournalSequence {
			return Record{}, ErrPreviousDigestMismatch
		}
		if record.RecordDigest != canonical.RecordDigest {
			return Record{}, ErrDigestMismatch
		}
	} else {
		record.JournalSequence = 0
		record.PreviousDigest = ""
	}
	if existing, ok := findDuplicateRecordLocked(view, record); ok {
		return existing, ErrDuplicateRecord
	}
	if err := j.validateTransitionAuthorizationLocked(view, record); err != nil {
		return Record{}, err
	}
	if err := ValidateTransition(canonicalPrior, record.State); err != nil {
		return Record{}, err
	}
	return j.publishCanonicalRecordLocked(view, record, func(published Record) {
		j.applyViewLocked(view, published)
	})
}

func (r Record) CopyForJournal() Record {
	r.Identity = r.Identity.Copy()
	return r
}

func refreshOutstandingCounterLocked(view *OperationView) {
	outstanding := false
	for _, req := range view.CounterRequests {
		if CounterRequestUnresolved(req.State) {
			outstanding = true
			break
		}
	}
	view.OutstandingCounterRequest = outstanding
}

func (j *InMemoryJournal) applyViewLocked(view *OperationView, r Record) {
	if r.State == StateTPMAdvancementConfirmed {
		view.CounterGeneration = r.CounterGeneration
	}
	if r.State == StateEffectStarted {
		view.OutstandingEffectID = r.Identity.ExternalEffectID
	}
	if r.RetryAuthorizationID != "" {
		if auth, ok := j.retryAuthorizations[r.RetryAuthorizationID]; ok {
			view.RetryAuthorizations[auth.RetryAuthorizationID] = auth
		}
		rr := r.CopyForJournal()
		view.RetryAuthorization = &rr
		view.RetryAuthorizationID = r.RetryAuthorizationID
		view.RetryAuthorizationConsumed = false
		view.AuthorizedExecutionAttempt = r.ExecutionAttempt
	}
	if r.ExecutionAuthorizationID != "" {
		if auth, ok := j.executionAuthorizations[r.ExecutionAuthorizationID]; ok {
			view.ExecutionAuthorizations[auth.AuthorizationID] = auth
		}
	}
	refreshOutstandingCounterLocked(view)
}

func (j *InMemoryJournal) Lookup(operationID string) (OperationView, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.corrupt {
		return OperationView{}, false, ErrJournalCorrupt
	}
	view, ok := j.operations[operationID]
	if !ok {
		return OperationView{}, false, nil
	}
	return cloneOperationView(view), true, nil
}

func (j *InMemoryJournal) History(operationID string) ([]Record, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.corrupt {
		return nil, ErrJournalCorrupt
	}
	view, ok := j.operations[operationID]
	if !ok {
		return nil, ErrOperationNotFound
	}
	return cloneRecords(view.History), nil
}

func (j *InMemoryJournal) CloneSnapshot() JournalSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := JournalSnapshot{
		History:                 cloneRecords(j.history),
		HighestSequence:         j.highest,
		Rollback:                j.rollback,
		Takeovers:               append([]LeaseTakeoverEvent(nil), j.takeovers...),
		CounterRequests:         make(map[string]CounterRequest),
		EffectLedger:            make(map[string]EffectLedgerEntry),
		RetryAuthorizations:     make(map[string]RetryAuthorization),
		ExecutionAuthorizations: make(map[string]ExecutionAuthorization),
		Corrupted:               j.corrupt,
	}
	s.Rollback.MissingRanges = append([]RollbackRange(nil), j.rollback.MissingRanges...)
	s.Rollback.AffectedOperationIDs = append([]string(nil), j.rollback.AffectedOperationIDs...)
	for k, v := range j.counterRequests {
		s.CounterRequests[k] = v
	}
	for k, v := range j.effectLedger {
		s.EffectLedger[k] = v
	}
	for k, v := range j.retryAuthorizations {
		s.RetryAuthorizations[k] = v
	}
	for k, v := range j.executionAuthorizations {
		s.ExecutionAuthorizations[k] = v
	}
	return s
}

func (j *InMemoryJournal) RollbackToSequence(sequence uint64) error {
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.rollbackRequested = true
	j.rollback.Status = RollbackDetectedStatus
	j.rollback.HighestObserved = j.highest
	j.rollback.CurrentlyObserved = j.highest
	j.rollback.Target = sequence
	j.rollback.PreviousDigest = j.currentDigestLocked()
	j.rollback.CurrentDigest = j.rollback.PreviousDigest
	j.rollback.AnchorAssurance = "EXTERNAL_ANCHOR_UNVERIFIED"
	j.rollback.DetectionReason = "in-memory rollback simulation"
	j.rollback.MissingRanges = nil
	j.rollback.AffectedOperationIDs = nil
	if sequence > j.highest {
		j.rollback.AnchorMismatch = true
		j.rollback.DetectionReason = "target exceeds observed highest"
	}
	if sequence == 0 {
		j.rollback.MissingRanges = []RollbackRange{{Start: 1, End: j.highest}}
		j.rollback.DetectionReason = "rollback to zero"
	} else if sequence < j.highest {
		j.rollback.MissingRanges = []RollbackRange{{Start: sequence + 1, End: j.highest}}
	}
	for id := range j.operations {
		j.rollback.AffectedOperationIDs = append(j.rollback.AffectedOperationIDs, id)
	}
	j.rollback.Corrupted = j.corrupt
	if j.corrupt {
		return ErrJournalCorrupt
	}
	return ErrRollbackDetected
}

func (j *InMemoryJournal) Takeover(operationID, previousOwner string, previousRecoveryGeneration, previousFencingGeneration uint64, newOwner string) (Lease, error) {
	if hook := j.getBeforeTakeoverAdmissionHook(); hook != nil {
		hook()
	}
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.corrupt {
		return Lease{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return Lease{}, ErrRollbackDetected
	}
	view, ok := j.operations[operationID]
	if !ok {
		return Lease{}, ErrOperationNotFound
	}
	if previousOwner == "" || previousOwner != view.Lease.RecoveryOwner || previousRecoveryGeneration == 0 || previousRecoveryGeneration != view.Lease.RecoveryGeneration {
		return Lease{}, ErrStaleOwner
	}
	if previousFencingGeneration == 0 || previousFencingGeneration != view.FencingGeneration {
		return Lease{}, ErrStaleFencing
	}
	if newOwner == "" || newOwner == previousOwner {
		return Lease{}, ErrLeaseConflict
	}
	if IsTerminal(view.Latest.State) {
		return Lease{}, ErrQuarantined
	}
	if view.Lease.RecoveryGeneration == math.MaxUint64 || view.FencingGeneration == math.MaxUint64 {
		return Lease{}, ErrSequenceExhausted
	}
	newLease := Lease{RecoveryOwner: newOwner, RecoveryGeneration: view.Lease.RecoveryGeneration + 1}
	newFencing := view.FencingGeneration + 1
	identity := view.Identity.Copy()
	identity.FencingGeneration = newFencing
	takeoverID := fmt.Sprintf("takeover-%s-%d", operationID, j.highest+1)
	evidenceAssurance := view.Latest.EvidenceAssurance
	if evidenceAssurance == "" {
		evidenceAssurance = AssuranceModelOnly
	}
	evidenceDigest := view.Latest.EvidenceDigest
	if evidenceDigest == "" {
		evidenceDigest = "lease-takeover:" + previousOwner + ":" + newOwner
	}
	event := Record{
		Identity:                   identity,
		TransitionType:             TransitionLeaseTakeover,
		PriorState:                 view.Latest.State,
		State:                      view.Latest.State,
		ExecutionAttempt:           view.Latest.ExecutionAttempt,
		ExecutionCount:             view.Latest.ExecutionCount,
		RecoveryOwner:              newOwner,
		RecoveryGeneration:         newLease.RecoveryGeneration,
		FencingGeneration:          newFencing,
		CounterGeneration:          view.CounterGeneration,
		CounterRequestID:           view.Latest.CounterRequestID,
		EvidenceID:                 view.Latest.EvidenceID,
		EvidenceDigest:             evidenceDigest,
		EvidenceAssurance:          evidenceAssurance,
		ObservationType:            view.Latest.ObservationType,
		Evidence:                   view.Latest.Evidence,
		ExecutionAuthorizationID:   view.Latest.ExecutionAuthorizationID,
		RetryAuthorizationID:       view.Latest.RetryAuthorizationID,
		TakeoverID:                 takeoverID,
		PreviousOwner:              previousOwner,
		PreviousRecoveryGeneration: previousRecoveryGeneration,
		PreviousFencingGeneration:  previousFencingGeneration,
	}
	if event.TakeoverID == "" || event.PreviousOwner == "" || event.RecoveryOwner == "" || event.RecoveryOwner == event.PreviousOwner || event.RecoveryGeneration != previousRecoveryGeneration+1 || event.FencingGeneration != previousFencingGeneration+1 || event.Identity.FencingGeneration != event.FencingGeneration {
		return Lease{}, ErrLeaseConflict
	}
	if err := event.Validate(); err != nil {
		return Lease{}, err
	}
	_, err := j.publishCanonicalRecordLocked(view, event, func(published Record) {
		view.Lease = newLease
		view.FencingGeneration = newFencing
		view.Identity = identity
		j.takeovers = append(j.takeovers, LeaseTakeoverEvent{
			TakeoverID:                 published.TakeoverID,
			AttemptID:                  published.Identity.AttemptID,
			ProtocolEpochText:          fmt.Sprint(uint64(published.Identity.ProtocolEpoch)),
			OperationID:                operationID,
			PreviousOwner:              published.PreviousOwner,
			NewOwner:                   published.RecoveryOwner,
			TakeoverReason:             "coordinator-takeover",
			PreviousRecoveryGeneration: published.PreviousRecoveryGeneration,
			NewRecoveryGeneration:      published.RecoveryGeneration,
			PreviousFencingGeneration:  published.PreviousFencingGeneration,
			NewFencingGeneration:       published.FencingGeneration,
			JournalSequence:            published.JournalSequence,
			PreviousDigest:             published.PreviousDigest,
			EventDigest:                published.RecordDigest,
		})
	})
	if err != nil {
		return Lease{}, err
	}
	return newLease, nil
}

func validCounterRequestIdentity(req CounterRequest) bool {
	if req.CounterRequestID == "" || req.AttemptID == "" || req.OperationID == "" || req.ExternalEffectID == "" || req.EffectFingerprint == "" || req.RequestDigest == "" || req.Owner == "" || req.ProtocolEpoch == 0 || req.RecoveryGeneration == 0 || req.FencingGeneration == 0 {
		return false
	}
	if req.RequestedGeneration != req.ExpectedGeneration+1 || req.RequestedGeneration == 0 || req.ObservedGeneration != 0 {
		return false
	}
	digestIdentity := OperationIdentity{OperationID: req.OperationID, ProtocolEpoch: req.ProtocolEpoch, EffectFingerprint: req.EffectFingerprint}
	return req.RequestDigest == counterRequestDigestValue(digestIdentity, req.ExpectedGeneration, req.RequestedGeneration)
}

func (j *InMemoryJournal) noteCounterObservedLocked(req CounterRequest, observed uint64) CounterRequest {
	req.ObservedGeneration = observed
	j.counterRequests[req.CounterRequestID] = req
	if view := j.operations[req.OperationID]; view != nil {
		view.CounterRequests[req.CounterRequestID] = req
		refreshOutstandingCounterLocked(view)
	}
	return req
}

func sameCounterRequestPayload(a, b CounterRequest) bool {
	a.JournalSequence = 0
	b.JournalSequence = 0
	return a == b
}

func (j *InMemoryJournal) recordCounterRequestLocked(req CounterRequest) (CounterRequest, error) {
	if j.corrupt {
		return CounterRequest{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return CounterRequest{}, ErrRollbackDetected
	}
	if !validCounterRequestIdentity(req) || req.State != CounterRequestCreated {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	if existing, ok := j.counterRequests[req.CounterRequestID]; ok {
		if !sameCounterRequestPayload(existing, req) {
			return CounterRequest{}, ErrCounterRequestConflict
		}
		return existing, ErrDuplicateRecord
	}
	view, ok := j.operations[req.OperationID]
	if !ok {
		return CounterRequest{}, ErrOperationNotFound
	}
	if view.Identity.AttemptID != req.AttemptID || view.Identity.ProtocolEpoch != req.ProtocolEpoch || view.Identity.ExternalEffectID != req.ExternalEffectID || view.Identity.EffectFingerprint != req.EffectFingerprint {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	if req.Owner != view.Lease.RecoveryOwner || req.RecoveryGeneration != view.Lease.RecoveryGeneration {
		return CounterRequest{}, ErrStaleOwner
	}
	if req.FencingGeneration != view.FencingGeneration || view.Identity.FencingGeneration != view.FencingGeneration {
		return CounterRequest{}, ErrStaleFencing
	}
	if IsTerminal(view.Latest.State) {
		return CounterRequest{}, ErrQuarantined
	}
	for _, outstanding := range view.CounterRequests {
		if CounterRequestUnresolved(outstanding.State) {
			return CounterRequest{}, ErrCounterRequestUnresolved
		}
	}
	req.JournalSequence = j.highest
	j.counterRequests[req.CounterRequestID] = req
	view.CounterRequests[req.CounterRequestID] = req
	refreshOutstandingCounterLocked(view)
	return req, nil
}

func (j *InMemoryJournal) updateCounterRequestLocked(req CounterRequest) (CounterRequest, error) {
	if j.corrupt {
		return CounterRequest{}, ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return CounterRequest{}, ErrRollbackDetected
	}
	existing, ok := j.counterRequests[req.CounterRequestID]
	if !ok {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	if existing.AttemptID != req.AttemptID || existing.ProtocolEpoch != req.ProtocolEpoch || existing.OperationID != req.OperationID || existing.ExternalEffectID != req.ExternalEffectID || existing.EffectFingerprint != req.EffectFingerprint || existing.ExpectedGeneration != req.ExpectedGeneration || existing.RequestedGeneration != req.RequestedGeneration || existing.RequestDigest != req.RequestDigest || existing.Owner != req.Owner || existing.RecoveryGeneration != req.RecoveryGeneration || existing.FencingGeneration != req.FencingGeneration {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	if err := ValidateCounterRequestTransition(existing.State, req.State); err != nil {
		return CounterRequest{}, err
	}
	if (req.State == CounterAdvancementConfirmed || req.State == CounterAdvancementLostAck) && req.ObservedGeneration != req.RequestedGeneration {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	view, ok := j.operations[req.OperationID]
	if !ok {
		return CounterRequest{}, ErrOperationNotFound
	}
	if viewCounter, ok := view.CounterRequests[req.CounterRequestID]; !ok || viewCounter != existing {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	if view.Identity.AttemptID != req.AttemptID || view.Identity.ProtocolEpoch != req.ProtocolEpoch || view.Identity.ExternalEffectID != req.ExternalEffectID || view.Identity.EffectFingerprint != req.EffectFingerprint {
		return CounterRequest{}, ErrCounterRequestConflict
	}
	if req.Owner != view.Lease.RecoveryOwner || req.RecoveryGeneration != view.Lease.RecoveryGeneration {
		return CounterRequest{}, ErrStaleOwner
	}
	if req.FencingGeneration != view.FencingGeneration || view.Identity.FencingGeneration != view.FencingGeneration {
		return CounterRequest{}, ErrStaleFencing
	}
	if IsTerminal(view.Latest.State) {
		return CounterRequest{}, ErrQuarantined
	}
	req.JournalSequence = j.highest
	j.counterRequests[req.CounterRequestID] = req
	view.CounterRequests[req.CounterRequestID] = req
	refreshOutstandingCounterLocked(view)
	return req, nil
}

func (j *InMemoryJournal) RecordCounterRequest(req CounterRequest) (CounterRequest, error) {
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.recordCounterRequestLocked(req)
}

func (j *InMemoryJournal) UpdateCounterRequest(req CounterRequest) (CounterRequest, error) {
	j.opMu.Lock()
	defer j.opMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.updateCounterRequestLocked(req)
}

func sameEvidence(a, b Evidence) bool { return a == b }

func validEffectStatus(s EffectStatus) bool {
	switch s {
	case EffectNone, EffectPending, EffectSucceeded, EffectPartial, EffectAmbiguous, EffectUnknown, EffectAbsent:
		return true
	default:
		return false
	}
}

// recordEffectEntryLocked is the only path that writes effect ledger state.
// Callers must hold opMu and mu and must reach it from a journal-owned
// transaction that already checked current owner/fencing authority. It never
// creates authorizations or execution evidence; it only validates that the
// proposed entry is bound to an already-issued authorization and canonical
// history records, then applies monotonic state progression.
func (j *InMemoryJournal) recordEffectEntryLocked(entry EffectLedgerEntry) error {
	if j.corrupt {
		return ErrJournalCorrupt
	}
	if j.rollbackRequested {
		return ErrRollbackDetected
	}
	view, ok := j.operations[entry.Identity.OperationID]
	if !ok || view == nil || entry.Identity.OperationID != view.Identity.OperationID {
		return ErrIdentityConflict
	}
	if err := entry.Identity.Validate(); err != nil {
		return err
	}
	baseIdentity := view.Identity.Copy()
	entryIdentity := entry.Identity.Copy()
	if entryIdentity.EffectFingerprint != baseIdentity.EffectFingerprint {
		return ErrEffectFingerprintConflict
	}
	baseIdentity.FencingGeneration = 0
	entryIdentity.FencingGeneration = 0
	if entryIdentity != baseIdentity {
		return ErrIdentityConflict
	}
	if entry.AuthorizationID == "" || entry.AuthorizedAttempt == 0 {
		return ErrExecutionAuthorizationInvalid
	}
	auth, ok := j.executionAuthorizations[entry.AuthorizationID]
	if !ok || auth.journal != j || auth.AttemptID != entry.Identity.AttemptID || auth.ProtocolEpoch != entry.Identity.ProtocolEpoch || auth.OperationID != entry.Identity.OperationID || auth.ExternalEffectID != entry.Identity.ExternalEffectID || auth.EffectFingerprint != entry.Identity.EffectFingerprint || auth.ExecutionAttempt != entry.AuthorizedAttempt {
		return ErrExecutionAuthorizationInvalid
	}
	if viewAuth, ok := view.ExecutionAuthorizations[entry.AuthorizationID]; !ok || viewAuth != auth {
		return ErrExecutionAuthorizationInvalid
	}
	if auth.RetryAuthorizationID != "" {
		retry, ok := j.retryAuthorizations[auth.RetryAuthorizationID]
		if !ok || retry.AttemptID != auth.AttemptID || retry.ProtocolEpoch != auth.ProtocolEpoch || retry.OperationID != auth.OperationID || retry.ExternalEffectID != auth.ExternalEffectID || retry.EffectFingerprint != auth.EffectFingerprint || retry.ExecutionAttempt != auth.ExecutionAttempt || retry.Owner != auth.Owner || retry.RecoveryGeneration != auth.RecoveryGeneration || retry.FencingGeneration != auth.FencingGeneration || !retry.Consumed || retry.ConsumedByExecutionAuthorizationID != auth.AuthorizationID {
			return ErrRetryUnauthorized
		}
	}
	var startedRecord *Record
	for i := range view.History {
		r := view.History[i]
		if r.ExecutionAuthorizationID == auth.AuthorizationID && r.TransitionType == TransitionEffectStarted && r.ExecutionAttempt == auth.ExecutionAttempt {
			copyRecord := r
			startedRecord = &copyRecord
		}
	}
	if startedRecord == nil || entry.AuthorizationRecord != startedRecord.RecordDigest {
		return ErrExecutionAuthorizationInvalid
	}
	if startedRecord.RecoveryOwner != auth.Owner || startedRecord.RecoveryGeneration != auth.RecoveryGeneration || startedRecord.FencingGeneration != auth.FencingGeneration {
		return ErrExecutionAuthorizationInvalid
	}
	if entry.Identity.FencingGeneration != startedRecord.FencingGeneration {
		return ErrStaleFencing
	}
	authOwnerCurrent := auth.Owner == view.Lease.RecoveryOwner && auth.RecoveryGeneration == view.Lease.RecoveryGeneration
	authFencingCurrent := auth.FencingGeneration == view.FencingGeneration
	if !authOwnerCurrent || !authFencingCurrent {
		// A stale authority may not advance invocation, counts, or unobserved
		// status after a takeover. The only permitted stale-authored update is
		// synchronizing observed/committed ledger state that is already backed
		// by canonical history records under the current owner and fencing.
		if !entry.EffectObserved {
			if !authOwnerCurrent {
				return ErrStaleOwner
			}
			return ErrStaleFencing
		}
	}

	existing, hasExisting := j.effectLedger[entry.Identity.ExternalEffectID]
	viewLedger, hasViewLedger := view.EffectLedger[entry.Identity.ExternalEffectID]
	if hasExisting != hasViewLedger || (hasExisting && viewLedger != existing) {
		return ErrExternalEffectConflict
	}
	// Under current authority an exact duplicate is a pure idempotent no-op,
	// including non-invoked UNKNOWN/NONE states whose cumulative count is zero.
	if hasExisting && entry == existing && authOwnerCurrent && authFencingCurrent {
		return nil
	}
	newAttempt := !hasExisting
	if hasExisting {
		if existing.AuthorizedAttempt != entry.AuthorizedAttempt {
			if entry.AuthorizedAttempt != existing.AuthorizedAttempt+1 {
				return ErrExternalEffectConflict
			}
			newAttempt = true
		}
		if newAttempt {
			// A new authorized attempt may advance the fencing authority
			// after a takeover, but the external identity and fingerprint
			// remain immutable and fencing must never regress.
			if existing.Identity.FencingGeneration > entry.Identity.FencingGeneration {
				return ErrStaleFencing
			}
			existingBase := existing.Identity
			entryBase := entry.Identity
			existingBase.FencingGeneration = 0
			entryBase.FencingGeneration = 0
			if existingBase != entryBase {
				return ErrExternalEffectConflict
			}
		} else if existing.Identity != entry.Identity {
			return ErrExternalEffectConflict
		}
		if existing.Committed && !newAttempt {
			if entry == existing {
				return nil
			}
			return ErrExternalEffectConflict
		}
		if existing.InvocationStarted && !entry.InvocationStarted && !newAttempt {
			return ErrExternalEffectConflict
		}
		if existing.EffectObserved && !entry.EffectObserved {
			return ErrExternalEffectConflict
		}
		if entry.ExecutionCount < existing.ExecutionCount && !newAttempt {
			return ErrExternalEffectConflict
		}
	}
	if !validEffectStatus(entry.Status) {
		return ErrExternalEffectConflict
	}
	if newAttempt {
		if !hasExisting && entry.AuthorizedAttempt != 1 {
			return ErrExecutionAuthorizationInvalid
		}
		if auth.Consumed {
			return ErrExecutionAuthorizationInvalid
		}
		if hasExisting && existing.Committed {
			return ErrExternalEffectConflict
		}
		if entry.Status != EffectPending || entry.InvocationStarted || entry.ActualAttempt != 0 || entry.EffectObserved || entry.Committed || entry.Evidence != (Evidence{}) {
			return ErrExecutionAuthorizationInvalid
		}
		if entry.AuthorizationRecord != startedRecord.RecordDigest {
			return ErrExecutionAuthorizationInvalid
		}
		baseCount := uint64(0)
		if hasExisting {
			baseCount = existing.ExecutionCount
		}
		if entry.ExecutionCount != baseCount {
			return ErrExternalEffectConflict
		}
	} else {
		// Same attempt update.
		if entry.InvocationStarted != auth.Consumed {
			return ErrExecutionAuthorizationInvalid
		}
		baseCount := existing.ExecutionCount
		if existing.Status != EffectPending || existing.InvocationStarted {
			if existing.ExecutionCount == 0 {
				return ErrExternalEffectConflict
			}
			baseCount = existing.ExecutionCount - 1
		}
		if entry.InvocationStarted {
			if !auth.Consumed || entry.ActualAttempt != entry.AuthorizedAttempt || entry.ExecutionCount != baseCount+1 {
				return ErrExecutionAuthorizationInvalid
			}
			if entry.Status == EffectPending || entry.Status == "" {
				return ErrExternalEffectConflict
			}
		} else {
			if entry.ActualAttempt != 0 || entry.ExecutionCount != baseCount {
				return ErrExternalEffectConflict
			}
			switch entry.Status {
			case EffectPending, EffectNone, EffectUnknown:
			default:
				return ErrExternalEffectConflict
			}
		}
		if existing.Status != EffectPending {
			if entry.EffectObserved && !existing.EffectObserved {
				if entry.Status != EffectSucceeded {
					return ErrExternalEffectConflict
				}
			} else if entry.Status != existing.Status {
				return ErrExternalEffectConflict
			}
		}
	}
	if entry.EffectObserved {
		if !entry.InvocationStarted {
			return ErrExternalEffectConflict
		}
		if err := entry.Evidence.Validate(entry.Identity); err != nil {
			return ErrEvidenceInvalid
		}
		if entry.Evidence.Assurance != AssuranceModelOnly || entry.Evidence.ObservationType != ObservationEffectPresent || entry.Evidence.ExecutionAttempt != entry.AuthorizedAttempt {
			return ErrEvidenceInvalid
		}
		if entry.Status != EffectSucceeded {
			return ErrExternalEffectConflict
		}
		if hasExisting && existing.EffectObserved && !sameEvidence(entry.Evidence, existing.Evidence) {
			return ErrExternalEffectConflict
		}
		observedRecord := false
		for _, r := range view.History {
			if (r.State == StateEffectObserved || r.State == StateCompletionDurable) && r.ExecutionAuthorizationID == auth.AuthorizationID && r.ExecutionAttempt == auth.ExecutionAttempt && r.RecoveryOwner == view.Lease.RecoveryOwner && r.RecoveryGeneration == view.Lease.RecoveryGeneration && r.FencingGeneration == view.FencingGeneration && r.Evidence == entry.Evidence && r.EvidenceDigest == entry.Evidence.EvidenceDigest && r.Evidence.Assurance == AssuranceModelOnly && r.Evidence.ObservationType == ObservationEffectPresent {
				observedRecord = true
				break
			}
		}
		if !observedRecord {
			return ErrExternalEffectConflict
		}
	} else {
		if entry.Evidence != (Evidence{}) {
			return ErrExternalEffectConflict
		}
	}
	if entry.Committed {
		if !entry.EffectObserved {
			return ErrExternalEffectConflict
		}
		if hasExisting && !existing.Committed {
			if existing.Status != entry.Status || existing.ExecutionCount != entry.ExecutionCount || existing.ActualAttempt != entry.ActualAttempt || existing.AuthorizedAttempt != entry.AuthorizedAttempt || !existing.InvocationStarted || !existing.EffectObserved || !sameEvidence(existing.Evidence, entry.Evidence) {
				return ErrExternalEffectConflict
			}
		}
		completedRecord := false
		for _, r := range view.History {
			if r.State == StateCompletionDurable && r.ExecutionAuthorizationID == auth.AuthorizationID && r.ExecutionAttempt == auth.ExecutionAttempt && r.RecoveryOwner == view.Lease.RecoveryOwner && r.RecoveryGeneration == view.Lease.RecoveryGeneration && r.FencingGeneration == view.FencingGeneration && r.Evidence == entry.Evidence && r.EvidenceDigest == entry.Evidence.EvidenceDigest && r.Evidence.Assurance == AssuranceModelOnly && r.Evidence.ObservationType == ObservationEffectPresent {
				completedRecord = true
				break
			}
		}
		if !completedRecord {
			return ErrExternalEffectConflict
		}
	} else if hasExisting && existing.EffectObserved && !entry.Committed {
		if entry.Status != existing.Status || entry.ExecutionCount != existing.ExecutionCount || entry.ActualAttempt != existing.ActualAttempt || entry.AuthorizedAttempt != existing.AuthorizedAttempt || entry.InvocationStarted != existing.InvocationStarted || !sameEvidence(entry.Evidence, existing.Evidence) {
			return ErrExternalEffectConflict
		}
	}
	if hasExisting && entry == existing {
		return nil
	}
	j.effectLedger[entry.Identity.ExternalEffectID] = entry
	view.EffectLedger[entry.Identity.ExternalEffectID] = entry
	return nil
}
