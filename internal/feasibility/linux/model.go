package linux

import "errors"

// Pure model; no systemd or cgroup operations.
type UnitState string

const (
	Allocated            UnitState = "ALLOCATED"
	UnitIntentDurable    UnitState = "UNIT_INTENT_DURABLE"
	UnitCreated          UnitState = "UNIT_CREATED"
	UnitVerified         UnitState = "UNIT_VERIFIED"
	WorkloadStarting     UnitState = "WORKLOAD_STARTING"
	WorkloadActive       UnitState = "WORKLOAD_ACTIVE"
	StopRequested        UnitState = "STOP_REQUESTED"
	ScopeFenced          UnitState = "SCOPE_FENCED"
	TerminationRequested UnitState = "TERMINATION_REQUESTED"
	EmptyObserved        UnitState = "EMPTY_OBSERVED"
	EmptyVerified        UnitState = "EMPTY_VERIFIED"
	Quarantined          UnitState = "QUARANTINED"
)

var transitions = map[UnitState][]UnitState{
	Allocated:            {UnitIntentDurable, Quarantined},
	UnitIntentDurable:    {UnitCreated, Quarantined},
	UnitCreated:          {UnitVerified, Quarantined},
	UnitVerified:         {WorkloadStarting, Quarantined},
	WorkloadStarting:     {WorkloadActive, Quarantined},
	WorkloadActive:       {StopRequested, Quarantined},
	StopRequested:        {ScopeFenced, Quarantined},
	ScopeFenced:          {TerminationRequested, Quarantined},
	TerminationRequested: {EmptyObserved, Quarantined},
	EmptyObserved:        {EmptyVerified, Quarantined},
	EmptyVerified:        {Quarantined},
	Quarantined:          {},
}

func CanTransition(from, to UnitState) bool {
	for _, candidate := range transitions[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

func ValidateTransition(from, to UnitState) error {
	if !CanTransition(from, to) {
		return errors.New("prohibited unit lifecycle transition")
	}
	return nil
}

type UnitRequest struct {
	Caller                 string
	AuthenticatedPrincipal string
	AuthorizedPrincipal    string
	RequestID              string
	AttemptID              string
	FencingGeneration      uint64
	UnitIdentity           string
	DBusMethod             string
	PriorState             UnitState
	State                  UnitState
}

func ValidateRequest(r UnitRequest) error {
	if r.Caller == "" || r.AuthenticatedPrincipal == "" || r.AuthorizedPrincipal == "" {
		return errors.New("missing principal identity")
	}
	if r.RequestID == "" || r.AttemptID == "" || r.UnitIdentity == "" {
		return errors.New("missing unit request identity")
	}
	if r.FencingGeneration == 0 {
		return errors.New("missing fencing generation")
	}
	return nil
}

func ValidateStale(r UnitRequest, currentGeneration uint64) error {
	if r.FencingGeneration != currentGeneration {
		return errors.New("stale fencing generation")
	}
	return nil
}
