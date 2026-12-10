-- Spike (#447): the engine tables the minimum path needs, ported from the
-- Postgres schema (engine.*). Mapping: uuid -> TEXT, timestamptz -> INTEGER
-- microseconds UTC, jsonb -> TEXT (JSON), enum -> TEXT CHECK, IDENTITY ->
-- INTEGER PRIMARY KEY AUTOINCREMENT. Not ported: request_dedupe,
-- definition_catalog, projection_checkpoints.

CREATE TABLE IF NOT EXISTS engine_instances (
    id              TEXT PRIMARY KEY,
    project_id      TEXT NOT NULL,
    instance_key    TEXT NOT NULL,
    definition_name TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'completed', 'failed', 'cancelled', 'terminated')),
    metadata        TEXT,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    UNIQUE (project_id, instance_key)
);

CREATE TABLE IF NOT EXISTS engine_runs (
    id                    TEXT PRIMARY KEY,
    project_id            TEXT NOT NULL,
    instance_id           TEXT NOT NULL REFERENCES engine_instances (id),
    run_number            INTEGER NOT NULL,
    definition_version    TEXT NOT NULL,
    status                TEXT NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'completed', 'failed', 'cancelled', 'waiting',
                          'terminated', 'suspended', 'quarantined', 'continued_as_new')),
    ready_at              INTEGER NOT NULL,
    attempt_count         INTEGER NOT NULL DEFAULT 0,
    last_error_code       TEXT,
    last_error_message    TEXT,
    claimed_by            TEXT,
    claimed_at            INTEGER,
    lease_expires_at      INTEGER,
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    result                TEXT,
    custom_status         TEXT,
    waiting_for           TEXT,
    completed_at          INTEGER,
    continued_from_run_id TEXT REFERENCES engine_runs (id),
    continued_to_run_id   TEXT REFERENCES engine_runs (id),
    parent_run_id         TEXT REFERENCES engine_runs (id),
    root_run_id           TEXT NOT NULL REFERENCES engine_runs (id),
    child_key             TEXT,
    child_depth           INTEGER NOT NULL CHECK (child_depth >= 0 AND child_depth <= 32),
    UNIQUE (instance_id, run_number),
    CHECK ((parent_run_id IS NULL AND child_key IS NULL AND child_depth = 0)
        OR (parent_run_id IS NOT NULL AND child_key IS NOT NULL AND child_depth > 0))
);
CREATE INDEX IF NOT EXISTS idx_engine_runs_claim
    ON engine_runs (status, ready_at, lease_expires_at) WHERE status IN ('queued', 'running');

CREATE TABLE IF NOT EXISTS engine_history (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id  TEXT NOT NULL,
    instance_id TEXT NOT NULL REFERENCES engine_instances (id),
    run_id      TEXT NOT NULL REFERENCES engine_runs (id),
    sequence_no INTEGER NOT NULL,
    event_type  TEXT NOT NULL,
    payload     TEXT,
    created_at  INTEGER NOT NULL,
    UNIQUE (run_id, sequence_no)
);

CREATE TABLE IF NOT EXISTS engine_activity_tasks (
    id                        TEXT PRIMARY KEY,
    project_id                TEXT NOT NULL,
    instance_id               TEXT NOT NULL REFERENCES engine_instances (id),
    run_id                    TEXT NOT NULL REFERENCES engine_runs (id),
    history_id                INTEGER REFERENCES engine_history (id),
    activity_key              TEXT NOT NULL,
    activity_type             TEXT NOT NULL,
    input                     TEXT,
    output                    TEXT,
    status                    TEXT NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'claimed', 'completed', 'failed', 'cancelled')),
    available_at              INTEGER NOT NULL,
    attempt_count             INTEGER NOT NULL DEFAULT 0,
    claimed_by                TEXT,
    claimed_at                INTEGER,
    lease_expires_at          INTEGER,
    last_error_code           TEXT,
    last_error_message        TEXT,
    completed_at              INTEGER,
    created_at                INTEGER NOT NULL,
    updated_at                INTEGER NOT NULL,
    max_attempts              INTEGER NOT NULL DEFAULT 1,
    initial_backoff_ms        INTEGER,
    max_backoff_ms            INTEGER,
    backoff_multiplier        REAL,
    execution_target          TEXT NOT NULL DEFAULT 'local' CHECK (execution_target IN ('local', 'remote')),
    lease_duration_ms         INTEGER,
    start_to_close_timeout_ms INTEGER,
    UNIQUE (run_id, activity_key)
);
CREATE INDEX IF NOT EXISTS idx_engine_activity_tasks_claim_local
    ON engine_activity_tasks (status, available_at, lease_expires_at)
    WHERE execution_target = 'local' AND status IN ('queued', 'claimed');

CREATE TABLE IF NOT EXISTS engine_child_workflows (
    id                           TEXT PRIMARY KEY,
    project_id                   TEXT NOT NULL,
    parent_instance_id           TEXT NOT NULL REFERENCES engine_instances (id),
    parent_run_id                TEXT NOT NULL REFERENCES engine_runs (id),
    child_key                    TEXT NOT NULL,
    requested_definition_name    TEXT NOT NULL,
    requested_definition_version TEXT NOT NULL,
    child_instance_id            TEXT NOT NULL REFERENCES engine_instances (id),
    child_instance_key           TEXT NOT NULL,
    current_child_run_id         TEXT NOT NULL REFERENCES engine_runs (id),
    terminal_child_run_id        TEXT REFERENCES engine_runs (id),
    root_run_id                  TEXT NOT NULL REFERENCES engine_runs (id),
    child_depth                  INTEGER NOT NULL CHECK (child_depth > 0 AND child_depth <= 32),
    continuation_count           INTEGER NOT NULL DEFAULT 0 CHECK (continuation_count >= 0),
    status                       TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'completed', 'failed', 'cancelled', 'terminated')),
    parent_wait_failed_at        INTEGER,
    parent_wait_error_code       TEXT,
    parent_wait_error_message    TEXT,
    created_at                   INTEGER NOT NULL,
    updated_at                   INTEGER NOT NULL,
    UNIQUE (project_id, child_instance_id),
    UNIQUE (project_id, parent_run_id, child_key)
);
CREATE INDEX IF NOT EXISTS idx_engine_child_workflows_current_child_run
    ON engine_child_workflows (project_id, current_child_run_id) WHERE status = 'active';

-- ordinal is the Postgres IDENTITY column; here it is the rowid, so the
-- uuid id becomes a UNIQUE column.
CREATE TABLE IF NOT EXISTS engine_inbox (
    ordinal          INTEGER PRIMARY KEY AUTOINCREMENT,
    id               TEXT NOT NULL UNIQUE,
    project_id       TEXT NOT NULL,
    instance_id      TEXT NOT NULL REFERENCES engine_instances (id),
    run_id           TEXT REFERENCES engine_runs (id),
    history_id       INTEGER REFERENCES engine_history (id),
    kind             TEXT NOT NULL,
    payload          TEXT,
    status           TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'claimed', 'processed', 'discarded')),
    available_at     INTEGER NOT NULL,
    claimed_by       TEXT,
    claimed_at       INTEGER,
    lease_expires_at INTEGER,
    dedupe_key       TEXT,
    resolved_at      INTEGER,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_engine_inbox_claim
    ON engine_inbox (status, available_at, lease_expires_at) WHERE status IN ('pending', 'claimed');
CREATE INDEX IF NOT EXISTS idx_engine_inbox_run ON engine_inbox (run_id, status);
CREATE UNIQUE INDEX IF NOT EXISTS idx_engine_inbox_dedupe
    ON engine_inbox (project_id, dedupe_key) WHERE dedupe_key IS NOT NULL;
