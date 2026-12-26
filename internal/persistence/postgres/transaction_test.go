package postgres

import (
	"testing"
)

func TestCommitOutcomesAreDistinct(t *testing.T) {
	outcomes := map[CommitOutcome]bool{}
	for _, outcome := range []CommitOutcome{Committed, NotCommitted, Unknown, CorruptInconsistent} {
		if outcomes[outcome] {
			t.Fatalf("duplicate outcome: %q", outcome)
		}
		outcomes[outcome] = true
	}
}

func TestUnknownCommitDoesNotMapToNotCommitted(t *testing.T) {
	unknown := Unknown
	if unknown == NotCommitted {
		t.Fatal("UNKNOWN must not equal NOT_COMMITTED")
	}
}
