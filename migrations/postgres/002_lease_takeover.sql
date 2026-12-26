-- Phase 5C.12B T9 lease-takeover canonical mirror and schema progression.
-- The Go migration runner owns the surrounding transaction. Do not place
-- BEGIN/COMMIT statements in migration files.

CREATE TABLE IF NOT EXISTS apex_lease_takeovers (
    operation_id TEXT NOT NULL REFERENCES apex_operations(operation_id),
    takeover_id TEXT NOT NULL CHECK (takeover_id <> ''),
    attempt_id TEXT NOT NULL CHECK (attempt_id <> ''),
    protocol_epoch NUMERIC(20,0) NOT NULL
        CHECK (protocol_epoch > 0 AND protocol_epoch <= 18446744073709551615),
    previous_owner TEXT NOT NULL CHECK (previous_owner <> ''),
    new_owner TEXT NOT NULL CHECK (new_owner <> ''),
    takeover_reason TEXT NOT NULL CHECK (takeover_reason <> ''),
    previous_recovery_generation NUMERIC(20,0) NOT NULL
        CHECK (previous_recovery_generation > 0 AND previous_recovery_generation <= 18446744073709551615),
    new_recovery_generation NUMERIC(20,0) NOT NULL
        CHECK (new_recovery_generation > 0 AND new_recovery_generation <= 18446744073709551615),
    previous_fencing_generation NUMERIC(20,0) NOT NULL
        CHECK (previous_fencing_generation > 0 AND previous_fencing_generation <= 18446744073709551615),
    new_fencing_generation NUMERIC(20,0) NOT NULL
        CHECK (new_fencing_generation > 0 AND new_fencing_generation <= 18446744073709551615),
    journal_sequence NUMERIC(20,0) NOT NULL
        CHECK (journal_sequence > 0 AND journal_sequence <= 18446744073709551615),
    previous_digest TEXT NOT NULL
        CHECK (previous_digest ~ '^[0-9a-f]{64}$'),
    event_digest TEXT NOT NULL
        CHECK (event_digest ~ '^[0-9a-f]{64}$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (operation_id, journal_sequence),
    UNIQUE (takeover_id),
    UNIQUE (journal_sequence),
    UNIQUE (operation_id, previous_recovery_generation),
    UNIQUE (operation_id, previous_fencing_generation),
    UNIQUE (operation_id, new_recovery_generation),
    UNIQUE (operation_id, new_fencing_generation),
    CHECK (new_owner <> previous_owner),
    CHECK (new_recovery_generation = previous_recovery_generation + 1),
    CHECK (new_fencing_generation = previous_fencing_generation + 1)
);

CREATE INDEX IF NOT EXISTS apex_lease_takeovers_operation_idx
    ON apex_lease_takeovers (operation_id, journal_sequence);

UPDATE apex_store_state
SET schema_version = 2,
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND schema_version = 1;
