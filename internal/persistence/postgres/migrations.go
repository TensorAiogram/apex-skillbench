package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"sort"
)

// Migration is a versioned PostgreSQL migration file. The runner verifies the
// exact file digest and never overwrites a recorded migration row.
type Migration struct {
	Version  int64
	Name     string
	Checksum string
	SQL      string
}

func ReadMigrationFile(version int64, name, path string) (Migration, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Migration{}, fmt.Errorf("postgres: read migration %d: %w", version, err)
	}
	return Migration{
		Version:  version,
		Name:     name,
		Checksum: fmt.Sprintf("%x", sha256.Sum256(b)),
		SQL:      string(b),
	}, nil
}

// ApplyMigrations applies migrations in ascending version order. A mismatch,
// duplicate version, or conflicting checksum aborts the migration transaction.
func ApplyMigrations(ctx context.Context, db *sql.DB, migrations []Migration) error {
	if len(migrations) == 0 {
		return fmt.Errorf("postgres: no migrations supplied")
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })

	for i, m := range migrations {
		if i > 0 && migrations[i-1].Version >= m.Version {
			return fmt.Errorf("postgres: migration versions must be unique and ascending")
		}
		if m.Version <= 0 || m.Name == "" || m.Checksum == "" || m.SQL == "" {
			return fmt.Errorf("postgres: invalid migration version %d", m.Version)
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("postgres: begin migrations: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS apex_schema_migrations (
    version BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    checksum TEXT NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
)`); err != nil {
		return fmt.Errorf("postgres: create migration table: %w", err)
	}

	for _, m := range migrations {
		var name, checksum string
		err := tx.QueryRowContext(ctx, `
SELECT name, checksum
FROM apex_schema_migrations
WHERE version = $1`, m.Version).Scan(&name, &checksum)
		if err == nil {
			if name != m.Name || checksum != m.Checksum {
				return fmt.Errorf("postgres: migration %d conflicts with recorded name/checksum", m.Version)
			}
			continue
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("postgres: lookup migration %d: %w", m.Version, err)
		}

		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			return fmt.Errorf("postgres: apply migration %d: %w", m.Version, err)
		}

		result, err := tx.ExecContext(ctx, `
INSERT INTO apex_schema_migrations (version, name, checksum)
VALUES ($1, $2, $3)
ON CONFLICT (version) DO NOTHING`, m.Version, m.Name, m.Checksum)
		if err != nil {
			return fmt.Errorf("postgres: record migration %d: %w", m.Version, err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("postgres: migration %d rows affected: %w", m.Version, err)
		}
		if rows != 1 {
			return fmt.Errorf("postgres: migration %d insertion conflict", m.Version)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("postgres: commit migrations: %w", err)
	}
	return nil
}

// VerifyAppliedMigrations verifies that recorded migrations match supplied
// exact migrations and that no unsupported future migration is recorded.
func VerifyAppliedMigrations(ctx context.Context, db *sql.DB, migrations []Migration) error {
	byVersion := make(map[int64]Migration, len(migrations))
	latest := int64(0)
	for _, m := range migrations {
		if _, exists := byVersion[m.Version]; exists {
			return fmt.Errorf("postgres: duplicate migration %d", m.Version)
		}
		byVersion[m.Version] = m
		if m.Version > latest {
			latest = m.Version
		}
	}

	rows, err := db.QueryContext(ctx, `SELECT version, name, checksum FROM apex_schema_migrations ORDER BY version`)
	if err != nil {
		return fmt.Errorf("postgres: query migrations: %w", err)
	}
	defer rows.Close()

	seen := int64(0)
	count := int64(0)
	previous := int64(0)
	for rows.Next() {
		var version int64
		var name, checksum string
		if err := rows.Scan(&version, &name, &checksum); err != nil {
			return fmt.Errorf("postgres: scan migration: %w", err)
		}
		m, exists := byVersion[version]
		if !exists {
			return fmt.Errorf("postgres: unsupported future migration version %d", version)
		}
		if name != m.Name || checksum != m.Checksum {
			return fmt.Errorf("postgres: migration %d mismatch", version)
		}
		if previous == 0 && version != 1 {
			return fmt.Errorf("postgres: first applied migration must be version 1")
		}
		if previous != 0 && version != previous+1 {
			return fmt.Errorf("postgres: migration versions are not contiguous: previous=%d version=%d", previous, version)
		}
		seen = version
		previous = version
		count++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("postgres: read migrations: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("postgres: no migrations applied")
	}
	if seen != latest {
		return fmt.Errorf("postgres: applied migration set is incomplete: latest=%d seen=%d", latest, seen)
	}
	return nil
}
