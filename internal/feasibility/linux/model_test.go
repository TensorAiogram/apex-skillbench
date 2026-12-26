package linux

import "testing"

func validRequest() UnitRequest {
	return UnitRequest{Caller: "supervisor-1", AuthenticatedPrincipal: "supervisor-1", AuthorizedPrincipal: "broker-1", RequestID: "req-1", AttemptID: "attempt-1", FencingGeneration: 7, UnitIdentity: "apex-workload-attempt1", DBusMethod: "StartUnit", PriorState: Allocated, State: Allocated}
}

func TestUnitLifecycle(t *testing.T) {
	sequence := []UnitState{Allocated, UnitIntentDurable, UnitCreated, UnitVerified, WorkloadStarting, WorkloadActive, StopRequested, ScopeFenced, TerminationRequested, EmptyObserved, EmptyVerified}
	for i := 1; i < len(sequence); i++ {
		if err := ValidateTransition(sequence[i-1], sequence[i]); err != nil {
			t.Fatalf("valid transition rejected: %s -> %s", sequence[i-1], sequence[i])
		}
	}
	if err := ValidateTransition(Allocated, WorkloadActive); err == nil {
		t.Fatal("bypass transition accepted")
	}
}

func TestUnitIdentityAndFencing(t *testing.T) {
	r := validRequest()
	if err := ValidateRequest(r); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStale(r, 8); err == nil {
		t.Fatal("stale fencing accepted")
	}
	bad := r
	bad.FencingGeneration = 0
	if err := ValidateRequest(bad); err == nil {
		t.Fatal("missing fencing accepted")
	}
	bad = r
	bad.AuthenticatedPrincipal = ""
	if err := ValidateRequest(bad); err == nil {
		t.Fatal("missing principal accepted")
	}
}

func TestDuplicateAndConcurrentStopAreNotImplicitSuccess(t *testing.T) {
	if err := ValidateTransition(WorkloadActive, StopRequested); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTransition(StopRequested, ScopeFenced); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTransition(ScopeFenced, TerminationRequested); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTransition(TerminationRequested, TerminationRequested); err == nil {
		t.Fatal("duplicate stop state accepted")
	}
}
