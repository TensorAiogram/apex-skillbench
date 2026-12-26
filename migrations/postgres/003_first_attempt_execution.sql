-- Phase 5C.12B first-attempt T3/T4 execution admission side records.
-- The Go migration runner owns the surrounding transaction. Do not place
-- BEGIN/COMMIT statements in migration files.

ALTER TABLE apex_operations
    ADD COLUMN IF NOT EXISTS outstanding_effect_id TEXT
        CHECK (outstanding_effect_id IS NULL OR outstanding_effect_id <> '');

CREATE TABLE IF NOT EXISTS apex_execution_authorizations (
    authorization_id TEXT PRIMARY KEY CHECK (authorization_id <> ''),
    operation_id TEXT NOT NULL REFERENCES apex_operations(operation_id),
    attempt_id TEXT NOT NULL CHECK (attempt_id <> ''),
    protocol_epoch NUMERIC(20,0) NOT NULL
        CHECK (protocol_epoch > 0 AND protocol_epoch <= 18446744073709551615),
    external_effect_id TEXT NOT NULL CHECK (external_effect_id <> ''),
    effect_fingerprint TEXT NOT NULL CHECK (effect_fingerprint <> ''),
    execution_attempt NUMERIC(20,0) NOT NULL
        CHECK (execution_attempt > 0 AND execution_attempt <= 18446744073709551615),
    recovery_owner TEXT NOT NULL CHECK (recovery_owner <> ''),
    recovery_generation NUMERIC(20,0) NOT NULL
        CHECK (recovery_generation > 0 AND recovery_generation <= 18446744073709551615),
    fencing_generation NUMERIC(20,0) NOT NULL
        CHECK (fencing_generation > 0 AND fencing_generation <= 18446744073709551615),
    retry_authorization_id TEXT,
    effect_authorized_sequence NUMERIC(20,0) NOT NULL
        CHECK (effect_authorized_sequence > 0 AND effect_authorized_sequence <= 18446744073709551615),
    effect_authorized_digest TEXT NOT NULL
        CHECK (effect_authorized_digest ~ '^[0-9a-f]{64}$'),
    effect_started_sequence NUMERIC(20,0) NOT NULL
        CHECK (effect_started_sequence > 0 AND effect_started_sequence <= 18446744073709551615),
    effect_started_digest TEXT NOT NULL
        CHECK (effect_started_digest ~ '^[0-9a-f]{64}$'),
    consumed BOOLEAN NOT NULL DEFAULT FALSE,
    consumed_journal_sequence NUMERIC(20,0) NOT NULL DEFAULT 0
        CHECK (consumed_journal_sequence >= 0 AND consumed_journal_sequence <= 18446744073709551615),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (operation_id, execution_attempt),
    UNIQUE (operation_id, effect_started_sequence),
    UNIQUE (operation_id, authorization_id),
    CHECK (retry_authorization_id IS NULL OR retry_authorization_id <> ''),
    CHECK (
        (consumed = FALSE AND consumed_journal_sequence = 0) OR
        (consumed = TRUE AND consumed_journal_sequence > 0)
    ),
    CHECK (effect_started_sequence = effect_authorized_sequence + 1),
    FOREIGN KEY (operation_id, effect_authorized_sequence)
        REFERENCES apex_canonical_records(operation_id, journal_sequence),
    FOREIGN KEY (operation_id, effect_started_sequence)
        REFERENCES apex_canonical_records(operation_id, journal_sequence)
);

CREATE INDEX IF NOT EXISTS apex_execution_authorizations_operation_idx
    ON apex_execution_authorizations (operation_id, execution_attempt);

CREATE TABLE IF NOT EXISTS apex_effect_ledger (
    operation_id TEXT NOT NULL REFERENCES apex_operations(operation_id),
    external_effect_id TEXT NOT NULL CHECK (external_effect_id <> ''),
    attempt_id TEXT NOT NULL CHECK (attempt_id <> ''),
    protocol_epoch NUMERIC(20,0) NOT NULL
        CHECK (protocol_epoch > 0 AND protocol_epoch <= 18446744073709551615),
    effect_fingerprint TEXT NOT NULL CHECK (effect_fingerprint <> ''),
    fencing_generation NUMERIC(20,0) NOT NULL
        CHECK (fencing_generation > 0 AND fencing_generation <= 18446744073709551615),
    authorized_attempt NUMERIC(20,0) NOT NULL
        CHECK (authorized_attempt > 0 AND authorized_attempt <= 18446744073709551615),
    actual_attempt NUMERIC(20,0) NOT NULL DEFAULT 0
        CHECK (actual_attempt >= 0 AND actual_attempt <= 18446744073709551615),
    execution_count NUMERIC(20,0) NOT NULL DEFAULT 0
        CHECK (execution_count >= 0 AND execution_count <= 18446744073709551615),
    status TEXT NOT NULL CHECK (status IN ('none', 'pending', 'succeeded', 'partial', 'ambiguous', 'unknown', 'absent')),
    authorization_record TEXT NOT NULL CHECK (authorization_record ~ '^[0-9a-f]{64}$'),
    authorization_id TEXT NOT NULL,
    invocation_started BOOLEAN NOT NULL DEFAULT FALSE,
    effect_observed BOOLEAN NOT NULL DEFAULT FALSE,
    committed BOOLEAN NOT NULL DEFAULT FALSE,
    evidence_id TEXT,
    evidence_digest TEXT,
    evidence_assurance TEXT,
    observation_type TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (operation_id, external_effect_id),
    UNIQUE (operation_id, authorized_attempt),
    UNIQUE (authorization_id),
    FOREIGN KEY (operation_id, authorization_id)
        REFERENCES apex_execution_authorizations(operation_id, authorization_id),
    CHECK (NOT (invocation_started AND status = 'pending')),
    CHECK (
        status <> 'pending' OR
        (invocation_started = FALSE AND actual_attempt = 0 AND effect_observed = FALSE AND committed = FALSE
         AND evidence_id IS NULL AND evidence_digest IS NULL AND evidence_assurance IS NULL AND observation_type IS NULL)
    ),
    CHECK (NOT committed OR effect_observed)
);

CREATE INDEX IF NOT EXISTS apex_effect_ledger_authorization_idx
    ON apex_effect_ledger (authorization_id);

UPDATE apex_store_state
SET schema_version = 3,
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND schema_version = 2;
