package postgres

import (
	"context"
	"os"
	"testing"
	"time"
)

func testMigrations(t *testing.T) []Migration {
	t.Helper()
	foundation, err := ReadMigrationFile(1, "foundation", "../../../migrations/postgres/001_foundation.sql")
	if err != nil {
		t.Fatal(err)
	}
	takeover, err := ReadMigrationFile(2, "lease_takeover", "../../../migrations/postgres/002_lease_takeover.sql")
	if err != nil {
		t.Fatal(err)
	}
	execution, err := ReadMigrationFile(3, "first_attempt_execution", "../../../migrations/postgres/003_first_attempt_execution.sql")
	if err != nil {
		t.Fatal(err)
	}
	return []Migration{foundation, takeover, execution}
}

func TestPostgreSQLLiveFoundation(t *testing.T) {
	dsn := os.Getenv("APEX_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("APEX_POSTGRES_TEST_DSN not configured")
	}
	if os.Getenv("APEX_POSTGRES_TEST_ALLOW_DESTRUCTIVE") != "1" {
		t.Skip("live PostgreSQL test requires APEX_POSTGRES_TEST_ALLOW_DESTRUCTIVE=1")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := Open(ctx, Config{
		DSN:          dsn,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
	})
	if err != nil {
		t.Fatalf("open PostgreSQL: %v", err)
	}
	defer db.Close()

	migrations := testMigrations(t)
	if err := ApplyMigrations(ctx, db, migrations); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if err := VerifyAppliedMigrations(ctx, db, migrations); err != nil {
		t.Fatalf("verify migrations: %v", err)
	}

	var ping string
	if err := db.QueryRowContext(ctx, `SELECT 'postgres-foundation-ok'`).Scan(&ping); err != nil {
		t.Fatal(err)
	}
	if ping != "postgres-foundation-ok" {
		t.Fatalf("unexpected ping: %q", ping)
	}

	var count int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM apex_schema_migrations
WHERE version = 1 AND name = 'foundation'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("migration foundation count = %d, want 1", count)
	}
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM apex_schema_migrations
WHERE version = 2 AND name = 'lease_takeover'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("migration lease_takeover count = %d, want 1", count)
	}
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM apex_schema_migrations
WHERE version = 3 AND name = 'first_attempt_execution'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("migration first_attempt_execution count = %d, want 1", count)
	}
	var schemaVersion int64
	if err := db.QueryRowContext(ctx, `
SELECT schema_version FROM apex_store_state WHERE singleton = TRUE`).Scan(&schemaVersion); err != nil {
		t.Fatal(err)
	}
	if schemaVersion != supportedStoreSchemaVersion {
		t.Fatalf("schema version = %d, want %d", schemaVersion, supportedStoreSchemaVersion)
	}
}
