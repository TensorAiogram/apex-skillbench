package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// TxFunc executes a complete domain write set in one PostgreSQL transaction.
// The caller must not perform external protocol calls inside this function.
type TxFunc func(*sql.Tx) error

// RunTx executes one atomic transaction and returns a precise outcome. A
// committed transaction is checked against its idempotency outcome before it is
// reported as COMMITTED.
func RunTx(ctx context.Context, db *sql.DB, commandScope, commandKey, transactionID, payloadDigest string, fn TxFunc) (CommitOutcome, error) {
	if commandScope == "" || commandKey == "" || transactionID == "" || payloadDigest == "" {
		return NotCommitted, fmt.Errorf("postgres: transaction identity is required")
	}

	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: false})
	if err != nil {
		return Unknown, fmt.Errorf("postgres: begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var existing struct {
		transactionID string
		payloadDigest string
		outcome       string
	}
	err = tx.QueryRowContext(ctx, `
SELECT transaction_id, payload_digest, outcome
FROM apex_idempotency_outcomes
WHERE command_scope = $1 AND command_key = $2`, commandScope, commandKey).
		Scan(&existing.transactionID, &existing.payloadDigest, &existing.outcome)
	if err == nil {
		if existing.payloadDigest != payloadDigest {
			return CorruptInconsistent, fmt.Errorf("postgres: conflicting idempotency payload")
		}
		if existing.outcome == string(Committed) {
			committed = true
			if err := tx.Commit(); err != nil {
				committed = false
				return Unknown, fmt.Errorf("postgres: commit idempotent read: %w", err)
			}
			return Committed, nil
		}
		if existing.outcome == string(NotCommitted) {
			committed = true
			if err := tx.Commit(); err != nil {
				committed = false
				return Unknown, fmt.Errorf("postgres: commit idempotency read: %w", err)
			}
			return NotCommitted, nil
		}
		return Unknown, fmt.Errorf("postgres: unresolved idempotency outcome")
	}
	if err != sql.ErrNoRows {
		return Unknown, fmt.Errorf("postgres: lookup idempotency: %w", err)
	}

	if err := fn(tx); err != nil {
		rollbackErr := tx.Rollback()
		committed = true
		if rollbackErr != nil {
			return Unknown, fmt.Errorf("postgres: write-set rejected and rollback indeterminate: fn=%v rollback=%v", err, rollbackErr)
		}
		var pqErr interface{ SQLState() string }
		if errors.As(err, &pqErr) {
			return NotCommitted, fmt.Errorf("postgres: write-set rejected: %w", err)
		}
		return NotCommitted, err
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO apex_idempotency_outcomes
(command_scope, command_key, transaction_id, payload_digest, outcome)
VALUES ($1, $2, $3, $4, 'COMMITTED')
ON CONFLICT (command_scope, command_key) DO NOTHING`, commandScope, commandKey, transactionID, payloadDigest); err != nil {
		classified := ClassifyCommitError(err)
		return classified, fmt.Errorf("postgres: write idempotency outcome: %w", err)
	}

	if err := tx.Commit(); err != nil {
		classified := ClassifyCommitError(err)
		return classified, fmt.Errorf("postgres: commit outcome: %w", err)
	}
	committed = true
	return Committed, nil
}
