package runner

import (
	"errors"
	"testing"
	"time"
)

func TestLifecycleTransitions(t *testing.T) {
	valid := []struct{ from, to Status }{
		{StatusPending, StatusPreparing},
		{StatusPending, StatusCancelled},
		{StatusPreparing, StatusReady},
		{StatusPreparing, StatusFailed},
		{StatusPreparing, StatusCancelled},
		{StatusReady, StatusEvaluating},
		{StatusReady, StatusFailed},
		{StatusReady, StatusCancelled},
		{StatusEvaluating, StatusCompleted},
		{StatusEvaluating, StatusFailed},
		{StatusEvaluating, StatusTimedOut},
		{StatusEvaluating, StatusCancelled},
	}
	for _, tc := range valid {
		if !ValidTransition(tc.from, tc.to) {
			t.Errorf("expected %s -> %s to be valid", tc.from, tc.to)
		}
	}

	all := []Status{StatusPending, StatusPreparing, StatusReady, StatusEvaluating,
		StatusCompleted, StatusFailed, StatusTimedOut, StatusCancelled}
	for _, from := range all {
		for _, to := range all {
			allowed := false
			for _, tc := range valid {
				if tc.from == from && tc.to == to {
					allowed = true
				}
			}
			if ValidTransition(from, to) != allowed {
				t.Errorf("ValidTransition(%s, %s) = %v, want %v", from, to, !allowed, allowed)
			}
		}
	}
	for _, terminal := range []Status{StatusCompleted, StatusFailed, StatusTimedOut, StatusCancelled} {
		if !IsTerminal(terminal) {
			t.Errorf("%s should be terminal", terminal)
		}
		for _, to := range all {
			if ValidTransition(terminal, to) {
				t.Errorf("terminal state %s must not transition to %s", terminal, to)
			}
		}
	}
	for _, s := range []Status{StatusPending, StatusPreparing, StatusReady, StatusEvaluating} {
		if IsTerminal(s) {
			t.Errorf("%s should not be terminal", s)
		}
	}
	if ValidStatus("BOGUS") {
		t.Error("unknown status should not be valid")
	}
}

func TestRunTransitionMutatesAndProtectsTerminalStates(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := &Run{Status: StatusPending, CreatedAt: base, UpdatedAt: base}
	next := base.Add(time.Minute)
	if err := r.TransitionAt(StatusPreparing, next); err != nil {
		t.Fatalf("transition: %v", err)
	}
	if r.Status != StatusPreparing || !r.UpdatedAt.Equal(next) || r.CompletedAt != nil {
		t.Fatalf("unexpected state after transition: %+v", r)
	}
	if err := r.TransitionAt(StatusReady, next.Add(time.Second)); err != nil {
		t.Fatalf("transition: %v", err)
	}
	if err := r.TransitionAt(StatusEvaluating, next.Add(2*time.Second)); err != nil {
		t.Fatalf("transition: %v", err)
	}
	done := next.Add(3 * time.Second)
	if err := r.TransitionAt(StatusCompleted, done); err != nil {
		t.Fatalf("transition: %v", err)
	}
	if r.CompletedAt == nil || !r.CompletedAt.Equal(done) || !IsTerminal(r.Status) {
		t.Fatalf("terminal state not recorded: %+v", r)
	}
	if err := r.TransitionAt(StatusFailed, done.Add(time.Second)); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition, got %v", err)
	}
	if r.Status != StatusCompleted {
		t.Fatalf("terminal status was overwritten: %s", r.Status)
	}
	if err := r.TransitionAt(StatusCompleted, done); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("self transition must fail, got %v", err)
	}
}

func TestInvalidTransitionsReturnErrors(t *testing.T) {
	cases := []struct{ from, to Status }{
		{StatusPending, StatusReady},
		{StatusPending, StatusEvaluating},
		{StatusPreparing, StatusEvaluating},
		{StatusReady, StatusCompleted},
		{StatusEvaluating, StatusPreparing},
		{StatusCompleted, StatusEvaluating},
		{"", StatusPending},
	}
	for _, tc := range cases {
		r := &Run{Status: tc.from}
		if err := r.TransitionAt(tc.to, time.Now()); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("%s -> %s: expected ErrInvalidTransition, got %v", tc.from, tc.to, err)
		}
		if r.Status != tc.from {
			t.Errorf("%s -> %s: status changed to %s on error", tc.from, tc.to, r.Status)
		}
	}
}

func TestNewRunID(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 34, 56, 0, time.UTC)
	reader := &fixedReader{data: []byte{0xa1, 0xb2, 0xc3, 0xd4}}
	id, err := NewRunID(now, reader)
	if err != nil {
		t.Fatal(err)
	}
	if id != "run-20261222t123456z-a1b2c3d4" {
		t.Fatalf("id = %q", id)
	}
	if !validIdentifier(id, 96) {
		t.Fatalf("generated id is not a valid identifier: %q", id)
	}
}

type fixedReader struct {
	data []byte
}

func (r *fixedReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, errors.New("eof")
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestValidateCheckDefinition(t *testing.T) {
	if err := ValidateCheckDefinition(benchmarkCheckCommand("true")); err != nil {
		t.Fatalf("valid check rejected: %v", err)
	}
	bad := benchmarkCheckCommand()
	if err := ValidateCheckDefinition(bad); err == nil {
		t.Fatal("empty argv must be rejected")
	}
}
