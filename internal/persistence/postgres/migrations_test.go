package postgres

import (
	"testing"
)

func TestReadMigrationFileAndChecksum(t *testing.T) {
	m, err := ReadMigrationFile(1, "foundation", "../../../migrations/postgres/001_foundation.sql")
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != 1 || m.Name != "foundation" {
		t.Fatalf("unexpected migration identity: %+v", m)
	}
	if len(m.Checksum) != 64 {
		t.Fatalf("checksum length = %d", len(m.Checksum))
	}
	if m.SQL == "" {
		t.Fatal("migration SQL is empty")
	}

	takeover, err := ReadMigrationFile(2, "lease_takeover", "../../../migrations/postgres/002_lease_takeover.sql")
	if err != nil {
		t.Fatal(err)
	}
	if takeover.Version != 2 || takeover.Name != "lease_takeover" || len(takeover.Checksum) != 64 || takeover.SQL == "" {
		t.Fatalf("unexpected takeover migration identity: %+v", takeover)
	}

	execution, err := ReadMigrationFile(3, "first_attempt_execution", "../../../migrations/postgres/003_first_attempt_execution.sql")
	if err != nil {
		t.Fatal(err)
	}
	if execution.Version != 3 || execution.Name != "first_attempt_execution" || len(execution.Checksum) != 64 || execution.SQL == "" {
		t.Fatalf("unexpected execution migration identity: %+v", execution)
	}
}
