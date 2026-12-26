package postgres

import (
	"errors"
)

// CommitOutcome is the storage adapter outcome. It intentionally mirrors the
// Phase 5C.10B contract and is not inferred from a Go driver error alone.
type CommitOutcome string

const (
	Committed           CommitOutcome = "COMMITTED"
	NotCommitted        CommitOutcome = "NOT_COMMITTED"
	Unknown             CommitOutcome = "UNKNOWN"
	CorruptInconsistent CommitOutcome = "CORRUPT_INCONSISTENT"
)

var (
	ErrUnknownOutcome = errors.New("postgres: commit outcome is unknown")
	ErrCorruptStore   = errors.New("postgres: corrupt or inconsistent state")
)

// ClassifyCommitError classifies errors only as strongly as the caller can prove.
// Network/timeout/connection-loss failures default to UNKNOWN. An explicit
// pre-commit validation or constraint rejection is NOT_COMMITTED.
func ClassifyCommitError(err error) CommitOutcome {
	if err == nil {
		return Committed
	}
	var pqErr interface{ SQLState() string }
	if errors.As(err, &pqErr) {
		switch pqErr.SQLState() {
		case "23505", "23503", "23514", "40001", "40P01", "42P01", "42703", "42804", "22023":
			return NotCommitted
		case "XX000", "58P01":
			return CorruptInconsistent
		}
	}
	return Unknown
}
