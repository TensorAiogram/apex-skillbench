package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

// AllocateCanonicalSequence allocates exactly one transactionally serialized
// global journal sequence. The caller must use the returned value in the same
// PostgreSQL transaction and must not reserve it outside that transaction.
func AllocateCanonicalSequence(ctx context.Context, tx *sql.Tx) (uint64, error) {
	var high string
	var maximum string
	if err := tx.QueryRowContext(ctx, `
SELECT high_watermark::text, maximum::text
FROM apex_sequence_allocators
WHERE allocator_name = 'canonical_journal_sequence'
FOR UPDATE`).Scan(&high, &maximum); err != nil {
		return 0, fmt.Errorf("postgres: lock canonical sequence allocator: %w", err)
	}

	h, err := strconv.ParseUint(high, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("postgres: parse sequence high-watermark: %w", err)
	}
	m, err := strconv.ParseUint(maximum, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("postgres: parse sequence maximum: %w", err)
	}
	if h == math.MaxUint64 || h >= m {
		return 0, fmt.Errorf("%w: canonical sequence exhausted", protocol.ErrSequenceExhausted)
	}
	next := h + 1
	if _, err := tx.ExecContext(ctx, `
UPDATE apex_sequence_allocators
SET high_watermark = $2::numeric,
    updated_at = clock_timestamp()
WHERE allocator_name = 'canonical_journal_sequence'
  AND high_watermark = $1::numeric`, h, next); err != nil {
		return 0, fmt.Errorf("postgres: update canonical sequence: %w", err)
	}
	return next, nil
}

// AllocateExecutionAuthorizationID is a durable allocator primitive. It has
// no protocol admission semantics and MUST only be called by T4/T3 domain code.
func AllocateExecutionAuthorizationID(ctx context.Context, tx *sql.Tx) (uint64, error) {
	var high string
	var maximum string
	if err := tx.QueryRowContext(ctx, `
SELECT high_watermark::text, maximum::text
FROM apex_sequence_allocators
WHERE allocator_name = 'execution_authorization_id'
FOR UPDATE`).Scan(&high, &maximum); err != nil {
		return 0, fmt.Errorf("postgres: lock authorization allocator: %w", err)
	}
	h, err := strconv.ParseUint(high, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("postgres: parse authorization high-watermark: %w", err)
	}
	m, err := strconv.ParseUint(maximum, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("postgres: parse authorization maximum: %w", err)
	}
	if h == math.MaxUint64 || h >= m {
		return 0, fmt.Errorf("%w: execution authorization allocator exhausted", protocol.ErrSequenceExhausted)
	}
	next := h + 1
	if _, err := tx.ExecContext(ctx, `
UPDATE apex_sequence_allocators
SET high_watermark = $2::numeric,
    updated_at = clock_timestamp()
WHERE allocator_name = 'execution_authorization_id'
  AND high_watermark = $1::numeric`, h, next); err != nil {
		return 0, fmt.Errorf("postgres: update authorization allocator: %w", err)
	}
	return next, nil
}
