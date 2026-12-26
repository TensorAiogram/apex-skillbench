package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

type ProtocolEpoch uint64

type State string

const (
	StatePrepared                State = "PREPARED"
	StateIntentDurable           State = "INTENT_DURABLE"
	StateTPMAdvancementRequested State = "TPM_ADVANCEMENT_REQUESTED"
	StateTPMAdvancementConfirmed State = "TPM_ADVANCEMENT_CONFIRMED"
	StateEffectAuthorized        State = "EFFECT_AUTHORIZED"
	StateEffectStarted           State = "EFFECT_STARTED"
	StateEffectObserved          State = "EFFECT_OBSERVED"
	StateAbsenceProven           State = "ABSENCE_PROVEN"
	StateCompletionDurable       State = "COMPLETION_DURABLE"
	StateReconciliationRequired  State = "RECONCILIATION_REQUIRED"
	StateQuarantined             State = "QUARANTINED"
)

var (
	ErrStaleOwner                    = errors.New("stale recovery owner")
	ErrStaleFencing                  = errors.New("stale fencing generation")
	ErrIdentityConflict              = errors.New("operation identity conflict")
	ErrInvalidTransition             = errors.New("invalid protocol transition")
	ErrOperationNotFound             = errors.New("operation not found")
	ErrCounterMismatch               = errors.New("monotonic counter mismatch")
	ErrEffectAmbiguous               = errors.New("external effect ambiguous")
	ErrReconciliationRequired        = errors.New("reconciliation required")
	ErrQuarantined                   = errors.New("operation quarantined")
	ErrConflict                      = errors.New("conflicting retry")
	ErrCounterUnavailable            = errors.New("fake monotonic counter unavailable")
	ErrCounterUnexpected             = errors.New("fake monotonic counter unexpected generation")
	ErrDuplicateRecord               = errors.New("duplicate journal transition")
	ErrJournalCorrupt                = errors.New("journal corrupt")
	ErrRollbackDetected              = errors.New("journal rollback detected")
	ErrExternalEffectConflict        = errors.New("external effect conflict")
	ErrExternalEffectRepeated        = errors.New("external effect repeated")
	ErrEffectFingerprintConflict     = errors.New("effect fingerprint conflict")
	ErrLeaseConflict                 = errors.New("recovery lease conflict")
	ErrSequenceExhausted             = errors.New("journal sequence exhausted")
	ErrDigestMismatch                = errors.New("record digest mismatch")
	ErrPreviousDigestMismatch        = errors.New("previous digest mismatch")
	ErrEvidenceInvalid               = errors.New("invalid evidence")
	ErrRetryUnauthorized             = errors.New("retry not authorized")
	ErrBudgetExhausted               = errors.New("reconciliation budget exhausted")
	ErrResetDetected                 = errors.New("counter reset detected")
	ErrCounterRequestConflict        = errors.New("counter request conflict")
	ErrPriorStateConflict            = errors.New("prior state conflict")
	ErrExecutionAuthorizationInvalid = errors.New("invalid execution authorization")
	ErrExecutionAuthorizationReplay  = errors.New("execution authorization replay")
	ErrCounterRequestUnresolved      = errors.New("counter request unresolved")
)

var terminal = map[State]bool{StateCompletionDurable: true, StateQuarantined: true}

var allowed = map[State][]State{
	StatePrepared:                {StateIntentDurable, StateQuarantined},
	StateIntentDurable:           {StateTPMAdvancementRequested, StateReconciliationRequired, StateQuarantined},
	StateTPMAdvancementRequested: {StateReconciliationRequired, StateTPMAdvancementConfirmed, StateQuarantined},
	StateTPMAdvancementConfirmed: {StateEffectAuthorized, StateReconciliationRequired, StateQuarantined},
	StateEffectAuthorized:        {StateEffectStarted, StateReconciliationRequired, StateQuarantined},
	StateEffectStarted:           {StateEffectObserved, StateReconciliationRequired, StateAbsenceProven, StateQuarantined},
	StateEffectObserved:          {StateCompletionDurable, StateReconciliationRequired, StateQuarantined},
	StateAbsenceProven:           {StateEffectAuthorized, StateReconciliationRequired, StateQuarantined},
	StateReconciliationRequired:  {StateEffectObserved, StateAbsenceProven, StateTPMAdvancementConfirmed, StateQuarantined},
	StateCompletionDurable:       {},
	StateQuarantined:             {},
}

func CanTransition(from, to State) bool {
	if terminal[from] {
		return false
	}
	for _, candidate := range allowed[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

func ValidateTransition(from, to State) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, from, to)
	}
	return nil
}

func IsTerminal(s State) bool { return terminal[s] }

// OperationIdentity is a sealed scalar identity. Sealed copies are rebuilt by the journal.
type OperationIdentity struct {
	AttemptID, OperationID, ExternalEffectID, IdempotencyKey, EffectFingerprint, IntentDigest string
	ProtocolEpoch                                                                             ProtocolEpoch
	FencingGeneration                                                                         uint64
}

func (i OperationIdentity) Validate() error {
	if i.AttemptID == "" || i.OperationID == "" || i.ExternalEffectID == "" || i.IdempotencyKey == "" || i.EffectFingerprint == "" || i.IntentDigest == "" {
		return ErrIdentityConflict
	}
	if i.ProtocolEpoch == 0 || i.FencingGeneration == 0 {
		return ErrIdentityConflict
	}
	return nil
}

func (i OperationIdentity) Digest() string {
	h := sha256.New()
	writeField := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	writeField(i.AttemptID)
	writeField(i.OperationID)
	writeField(i.ExternalEffectID)
	writeField(i.IdempotencyKey)
	writeField(i.EffectFingerprint)
	writeField(i.IntentDigest)
	var f [16]byte
	binary.BigEndian.PutUint64(f[0:8], uint64(i.ProtocolEpoch))
	binary.BigEndian.PutUint64(f[8:16], i.FencingGeneration)
	h.Write(f[:])
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (i OperationIdentity) Copy() OperationIdentity { return i }

type Lease struct {
	RecoveryOwner      string
	RecoveryGeneration uint64
}

func (l Lease) Validate() error {
	if l.RecoveryOwner == "" || l.RecoveryGeneration == 0 {
		return ErrStaleOwner
	}
	return nil
}

type TransitionType string

const (
	TransitionOperationCreated            TransitionType = "OPERATION_CREATED"
	TransitionIntentDurable               TransitionType = "INTENT_DURABLE"
	TransitionCounterAdvancementRequested TransitionType = "COUNTER_ADVANCEMENT_REQUESTED"
	TransitionCounterAdvancementConfirmed TransitionType = "COUNTER_ADVANCEMENT_CONFIRMED"
	TransitionEffectAuthorized            TransitionType = "EFFECT_AUTHORIZED"
	TransitionEffectStarted               TransitionType = "EFFECT_STARTED"
	TransitionEffectObserved              TransitionType = "EFFECT_OBSERVED"
	TransitionRetryAuthorized             TransitionType = "RETRY_AUTHORIZED"
	TransitionLeaseTakeover               TransitionType = "LEASE_TAKEOVER"
	TransitionReconciliationRequired      TransitionType = "RECONCILIATION_REQUIRED"
	TransitionAbsenceProven               TransitionType = "ABSENCE_PROVEN"
	TransitionCompletionDurable           TransitionType = "COMPLETION_DURABLE"
	TransitionQuarantined                 TransitionType = "QUARANTINED"
)

type EvidenceAssurance string

const (
	AssuranceModelOnly      EvidenceAssurance = "MODEL_ONLY"
	AssuranceAuthenticated  EvidenceAssurance = "AUTHENTICATED"
	AssuranceNativeVerified EvidenceAssurance = "NATIVE_VERIFIED"
)

type ObservationType string

const (
	ObservationEffectPresent ObservationType = "EFFECT_PRESENT"
	ObservationEffectAbsent  ObservationType = "EFFECT_ABSENT"
	ObservationEffectUnknown ObservationType = "EFFECT_UNKNOWN"
	ObservationUnavailable   ObservationType = "OBSERVATION_UNAVAILABLE"
	ObservationConflicting   ObservationType = "CONFLICTING_OBSERVATION"
)

type Evidence struct {
	EvidenceID, AttemptID, OperationID, ExternalEffectID, EffectFingerprint string
	ProtocolEpoch                                                           ProtocolEpoch
	ExecutionAttempt                                                        uint64
	ObserverID                                                              string
	ObservationType                                                         ObservationType
	Result                                                                  string
	Assurance                                                               EvidenceAssurance
	EvidenceDigest                                                          string
}

func (e Evidence) Validate(identity OperationIdentity) error {
	if e.EvidenceID == "" || e.AttemptID != identity.AttemptID || e.ProtocolEpoch != identity.ProtocolEpoch || e.OperationID != identity.OperationID || e.ExternalEffectID != identity.ExternalEffectID || e.EffectFingerprint != identity.EffectFingerprint {
		return ErrEvidenceInvalid
	}
	if e.ExecutionAttempt == 0 || e.ObserverID == "" || e.EvidenceDigest == "" {
		return ErrEvidenceInvalid
	}
	if e.Assurance != AssuranceModelOnly {
		return ErrEvidenceInvalid
	}
	switch e.ObservationType {
	case ObservationEffectPresent, ObservationEffectAbsent, ObservationEffectUnknown, ObservationUnavailable, ObservationConflicting:
	default:
		return ErrEvidenceInvalid
	}
	return nil
}

type Record struct {
	Identity                   OperationIdentity
	TransitionType             TransitionType
	PriorState                 State
	State                      State
	ExecutionAttempt           uint64
	ExecutionCount             uint64
	RecoveryOwner              string
	RecoveryGeneration         uint64
	FencingGeneration          uint64
	CounterGeneration          uint64
	CounterRequestID           string
	EvidenceID                 string
	EvidenceDigest             string
	EvidenceAssurance          EvidenceAssurance
	ObservationType            ObservationType
	Evidence                   Evidence
	ExecutionAuthorizationID   string
	RetryAuthorizationID       string
	TakeoverID                 string
	PreviousOwner              string
	PreviousRecoveryGeneration uint64
	PreviousFencingGeneration  uint64
	JournalSequence            uint64
	RecordDigest               string
	PreviousDigest             string
}

func (r Record) Validate() error {
	if err := r.Identity.Validate(); err != nil {
		return err
	}
	if r.RecoveryOwner == "" || r.RecoveryGeneration == 0 || r.FencingGeneration == 0 || r.ExecutionAttempt == 0 {
		return ErrIdentityConflict
	}
	if r.Identity.FencingGeneration != r.FencingGeneration {
		return ErrStaleFencing
	}
	// Sequence zero is allowed for unsigned journal proposals. The journal assigns it atomically.
	if r.EvidenceDigest == "" {
		return ErrIdentityConflict
	}
	if r.State == StateTPMAdvancementConfirmed && r.CounterGeneration == 0 {
		return ErrCounterMismatch
	}
	return nil
}

func EquivalentTransition(a, b Record) bool {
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
	if a.PreviousDigest != b.PreviousDigest || a.JournalSequence != b.JournalSequence || a.RecordDigest != b.RecordDigest {
		return false
	}
	return a.Evidence == b.Evidence
}

func (r Record) Digest() string {
	h := sha256.New()
	writeField := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	writeField(r.Identity.Digest())
	writeField(string(r.TransitionType))
	writeField(string(r.PriorState))
	writeField(string(r.State))
	var fixed [64]byte
	binary.BigEndian.PutUint64(fixed[0:8], r.ExecutionAttempt)
	binary.BigEndian.PutUint64(fixed[8:16], r.ExecutionCount)
	binary.BigEndian.PutUint64(fixed[16:24], r.RecoveryGeneration)
	binary.BigEndian.PutUint64(fixed[24:32], r.FencingGeneration)
	binary.BigEndian.PutUint64(fixed[32:40], r.CounterGeneration)
	binary.BigEndian.PutUint64(fixed[40:48], r.JournalSequence)
	binary.BigEndian.PutUint64(fixed[48:56], uint64(r.Identity.ProtocolEpoch))
	binary.BigEndian.PutUint64(fixed[56:64], r.Identity.FencingGeneration)
	h.Write(fixed[:])
	writeField(r.RecoveryOwner)
	writeField(r.CounterRequestID)
	writeField(r.ExecutionAuthorizationID)
	writeField(r.RetryAuthorizationID)
	writeField(r.TakeoverID)
	writeField(r.PreviousOwner)
	var takeoverFixed [16]byte
	binary.BigEndian.PutUint64(takeoverFixed[0:8], r.PreviousRecoveryGeneration)
	binary.BigEndian.PutUint64(takeoverFixed[8:16], r.PreviousFencingGeneration)
	h.Write(takeoverFixed[:])
	writeField(r.EvidenceID)
	writeField(r.EvidenceDigest)
	writeField(string(r.EvidenceAssurance))
	writeField(string(r.ObservationType))
	writeField(r.PreviousDigest)
	writeField(r.Evidence.EvidenceID)
	writeField(r.Evidence.AttemptID)
	writeField(r.Evidence.OperationID)
	writeField(r.Evidence.ExternalEffectID)
	writeField(r.Evidence.EffectFingerprint)
	writeField(r.Evidence.ObserverID)
	writeField(string(r.Evidence.ObservationType))
	writeField(r.Evidence.Result)
	writeField(r.Evidence.EvidenceDigest)
	var evidenceFixed [24]byte
	binary.BigEndian.PutUint64(evidenceFixed[0:8], uint64(r.Evidence.ProtocolEpoch))
	binary.BigEndian.PutUint64(evidenceFixed[8:16], r.Evidence.ExecutionAttempt)
	writeField(string(r.Evidence.Assurance))
	h.Write(evidenceFixed[:])
	return fmt.Sprintf("%x", h.Sum(nil))
}
