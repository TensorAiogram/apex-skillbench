package postgres

import (
	"errors"
	"testing"
)

type testPQError struct{ state string }

func (e testPQError) Error() string    { return "test postgres error" }
func (e testPQError) SQLState() string { return e.state }

func TestClassifyCommitError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want CommitOutcome
	}{
		{"nil", nil, Committed},
		{"unique violation", testPQError{state: "23505"}, NotCommitted},
		{"serialization", testPQError{state: "40001"}, NotCommitted},
		{"corruption", testPQError{state: "XX000"}, CorruptInconsistent},
		{"lost connection", errors.New("connection reset"), Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyCommitError(tt.err); got != tt.want {
				t.Fatalf("ClassifyCommitError(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}
