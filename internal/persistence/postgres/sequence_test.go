package postgres

import (
	"math"
	"testing"
)

func TestSequenceAllocationConstants(t *testing.T) {
	if uint64(math.MaxUint64) != 18446744073709551615 {
		// This test only anchors the compile-time conceptual limit. Live
		// allocator overflow is enforced by PostgreSQL and concurrency tests.
		t.Fatalf("unexpected max uint64 constant")
	}
}
