-- Phase 5C.12A/12B PostgreSQL persistence foundation.
-- The Go migration runner owns the surrounding transaction. Do not place
-- BEGIN/COMMIT statements in migration files.
-- This migration implements only fully specified foundation + T1 primitives.

CREATE TABLE IF NOT EXISTS apex_schema_migrations (
    version BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    checksum TEXT NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS apex_store_state (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    schema_version BIGINT NOT NULL,
    journal_highest_sequence NUMERIC(20,0) NOT NULL
        CHECK (journal_highest_sequence >= 0 AND journal_highest_sequence <= 18446744073709551615),
    journal_global_tip_digest TEXT
        CHECK (journal_global_tip_digest IS NULL OR journal_global_tip_digest ~ '^[0-9a-f]{64}$'),
    halt_scope TEXT,
    halt_status TEXT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

INSERT INTO apex_store_state (
    singleton,
    schema_version,
    journal_highest_sequence,
    halt_status
)
VALUES (TRUE, 1, 0, 'ACTIVE')
ON CONFLICT (singleton) DO NOTHING;

CREATE TABLE IF NOT EXISTS apex_operations (
    operation_id TEXT PRIMARY KEY
        CHECK (operation_id <> ''),
    attempt_id TEXT NOT NULL
        CHECK (attempt_id <> ''),
    external_effect_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    effect_fingerprint TEXT NOT NULL,
    intent_digest TEXT NOT NULL,
    protocol_epoch NUMERIC(20,0) NOT NULL
        CHECK (protocol_epoch > 0 AND protocol_epoch <= 18446744073709551615),
    recovery_owner TEXT NOT NULL
        CHECK (recovery_owner <> ''),
    recovery_generation NUMERIC(20,0) NOT NULL
        CHECK (recovery_generation > 0 AND recovery_generation <= 18446744073709551615),
    fencing_generation NUMERIC(20,0) NOT NULL
        CHECK (fencing_generation > 0 AND fencing_generation <= 18446744073709551615),
    counter_generation NUMERIC(20,0) NOT NULL DEFAULT 0
        CHECK (counter_generation >= 0 AND counter_generation <= 18446744073709551615),
    reconciliation_budget_maximum NUMERIC(20,0) NOT NULL
        CHECK (reconciliation_budget_maximum >= 0 AND reconciliation_budget_maximum <= 18446744073709551615),
    reconciliation_budget_current NUMERIC(20,0) NOT NULL
        CHECK (reconciliation_budget_current >= 0 AND reconciliation_budget_current <= 18446744073709551615),
    latest_sequence NUMERIC(20,0) NOT NULL
        CHECK (latest_sequence >= 0 AND latest_sequence <= 18446744073709551615),
    latest_digest TEXT
        CHECK (latest_digest IS NULL OR latest_digest ~ '^[0-9a-f]{64}$'),
    latest_state TEXT NOT NULL,
    terminal BOOLEAN NOT NULL DEFAULT FALSE,
    projection_version BIGINT NOT NULL DEFAULT 1 CHECK (projection_version > 0),
    projection_current BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS apex_canonical_records (
    operation_id TEXT NOT NULL REFERENCES apex_operations(operation_id),
    journal_sequence NUMERIC(20,0) NOT NULL
        CHECK (journal_sequence > 0 AND journal_sequence <= 18446744073709551615),
    record_digest TEXT NOT NULL
        CHECK (record_digest ~ '^[0-9a-f]{64}$'),
    previous_digest TEXT
        CHECK (previous_digest IS NULL OR previous_digest ~ '^[0-9a-f]{64}$'),
    record_format_version BIGINT NOT NULL CHECK (record_format_version > 0),
    digest_algorithm_id TEXT NOT NULL CHECK (digest_algorithm_id <> ''),
    payload_canonical_hex TEXT NOT NULL CHECK (payload_canonical_hex <> ''),
    payload_canonical_sha256 TEXT NOT NULL
        CHECK (payload_canonical_sha256 ~ '^[0-9a-f]{64}$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (operation_id, journal_sequence),
    UNIQUE (journal_sequence),
    UNIQUE (operation_id, record_digest)
);

CREATE TABLE IF NOT EXISTS apex_idempotency_outcomes (
    command_scope TEXT NOT NULL CHECK (command_scope <> ''),
    command_key TEXT NOT NULL CHECK (command_key <> ''),
    transaction_id TEXT NOT NULL CHECK (transaction_id <> ''),
    payload_digest TEXT NOT NULL
        CHECK (payload_digest ~ '^[0-9a-f]{64}$'),
    outcome TEXT NOT NULL CHECK (outcome IN ('COMMITTED', 'NOT_COMMITTED', 'UNKNOWN', 'CORRUPT_INCONSISTENT')),
    operation_id TEXT REFERENCES apex_operations(operation_id),
    journal_sequence NUMERIC(20,0)
        CHECK (journal_sequence IS NULL OR (journal_sequence > 0 AND journal_sequence <= 18446744073709551615)),
    record_digest TEXT
        CHECK (record_digest IS NULL OR record_digest ~ '^[0-9a-f]{64}$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (command_scope, command_key),
    UNIQUE (transaction_id)
);

CREATE TABLE IF NOT EXISTS apex_sequence_allocators (
    allocator_name TEXT PRIMARY KEY CHECK (allocator_name <> ''),
    high_watermark NUMERIC(20,0) NOT NULL
        CHECK (high_watermark >= 0 AND high_watermark <= 18446744073709551615),
    maximum NUMERIC(20,0) NOT NULL
        CHECK (maximum >= high_watermark AND maximum <= 18446744073709551615),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

INSERT INTO apex_sequence_allocators (
    allocator_name,
    high_watermark,
    maximum
)
VALUES (
    'canonical_journal_sequence',
    0,
    18446744073709551615
)
ON CONFLICT (allocator_name) DO NOTHING;

INSERT INTO apex_sequence_allocators (
    allocator_name,
    high_watermark,
    maximum
)
VALUES (
    'execution_authorization_id',
    0,
    18446744073709551615
)
ON CONFLICT (allocator_name) DO NOTHING;
