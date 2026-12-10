-- Spike (#447): the platform tables of the sync ingest write path, ported from
-- Postgres. uuid -> TEXT, timestamptz -> INTEGER microseconds UTC, jsonb ->
-- TEXT, text[] -> JSON array TEXT, numeric(12,6) -> REAL. No tsvector columns
-- (plan 2.5: escaped LIKE first). The span version trigger is a SQLite trigger.

CREATE TABLE IF NOT EXISTS projects (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS ingest_batches (
    id                      TEXT PRIMARY KEY,
    project_id              TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    batch_key               TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'processing',
    server_received_at      INTEGER NOT NULL,
    processing_started_at   INTEGER,
    processing_completed_at INTEGER,
    trace_count             INTEGER DEFAULT 0,
    span_count              INTEGER DEFAULT 0,
    event_count             INTEGER DEFAULT 0,
    accepted_count          INTEGER DEFAULT 0,
    rejected_count          INTEGER DEFAULT 0,
    attempt_count           INTEGER NOT NULL DEFAULT 0,
    last_error_code         TEXT,
    last_error_message      TEXT,
    last_error_at           INTEGER,
    created_at              INTEGER NOT NULL,
    UNIQUE (project_id, batch_key)
);

CREATE TABLE IF NOT EXISTS sessions (
    id          TEXT PRIMARY KEY,
    project_id  TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    external_id TEXT NOT NULL,
    name        TEXT,
    user_id     TEXT,
    metadata    TEXT DEFAULT '{}',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_project_external ON sessions (project_id, external_id);
CREATE INDEX IF NOT EXISTS idx_sessions_project_created_id_desc ON sessions (project_id, created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS traces (
    id                 TEXT PRIMARY KEY,
    project_id         TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    session_id         TEXT REFERENCES sessions (id) ON DELETE SET NULL,
    trace_id           TEXT NOT NULL,
    name               TEXT,
    user_id            TEXT,
    tags               TEXT DEFAULT '[]',
    environment        TEXT,
    release            TEXT,
    metadata           TEXT DEFAULT '{}',
    input              TEXT,
    output             TEXT,
    status             TEXT NOT NULL DEFAULT 'running',
    start_time         INTEGER,
    end_time           INTEGER,
    server_received_at INTEGER NOT NULL,
    duration_ms        INTEGER,
    total_spans        INTEGER DEFAULT 0,
    total_cost         REAL DEFAULT 0,
    error_count        INTEGER DEFAULT 0,
    total_tokens_in    INTEGER NOT NULL DEFAULT 0,
    total_tokens_out   INTEGER NOT NULL DEFAULT 0,
    version            INTEGER DEFAULT 1,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    UNIQUE (project_id, trace_id)
);
CREATE INDEX IF NOT EXISTS idx_traces_project_server_received ON traces (project_id, server_received_at DESC);
CREATE INDEX IF NOT EXISTS idx_traces_project_session ON traces (project_id, session_id);
CREATE INDEX IF NOT EXISTS idx_traces_project_started_at ON traces (project_id, start_time DESC);
CREATE INDEX IF NOT EXISTS idx_traces_status ON traces (project_id, status);

CREATE TABLE IF NOT EXISTS spans (
    id                         TEXT PRIMARY KEY,
    project_id                 TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    trace_id                   TEXT NOT NULL REFERENCES traces (id) ON DELETE CASCADE,
    span_id                    TEXT NOT NULL,
    parent_span_id             TEXT,
    name                       TEXT NOT NULL,
    type                       TEXT NOT NULL DEFAULT 'custom',
    status                     TEXT NOT NULL DEFAULT 'running',
    status_message             TEXT,
    level                      TEXT NOT NULL DEFAULT 'default',
    start_time                 INTEGER NOT NULL,
    end_time                   INTEGER,
    server_received_at         INTEGER NOT NULL,
    duration_ms                INTEGER,
    input                      TEXT,
    input_truncated            INTEGER DEFAULT 0,
    input_original_size_bytes  INTEGER,
    input_truncation_reason    TEXT,
    output                     TEXT,
    output_truncated           INTEGER DEFAULT 0,
    output_original_size_bytes INTEGER,
    output_truncation_reason   TEXT,
    model                      TEXT,
    provider                   TEXT,
    prompt_tokens              INTEGER,
    completion_tokens          INTEGER,
    total_tokens               INTEGER,
    total_cost                 REAL DEFAULT 0,
    metadata                   TEXT DEFAULT '{}',
    sequence                   INTEGER,
    depth                      INTEGER DEFAULT 0,
    version                    INTEGER DEFAULT 1,
    created_at                 INTEGER NOT NULL,
    updated_at                 INTEGER NOT NULL,
    UNIQUE (trace_id, span_id)
);
CREATE INDEX IF NOT EXISTS idx_spans_parent ON spans (trace_id, parent_span_id);
CREATE INDEX IF NOT EXISTS idx_spans_project ON spans (project_id);
CREATE INDEX IF NOT EXISTS idx_spans_start_time ON spans (start_time);
CREATE INDEX IF NOT EXISTS idx_spans_type ON spans (project_id, type);

CREATE TRIGGER IF NOT EXISTS spans_bump_trace_version_insert AFTER INSERT ON spans
BEGIN
    UPDATE traces SET version = version + 1, updated_at = NEW.updated_at WHERE id = NEW.trace_id;
END;
CREATE TRIGGER IF NOT EXISTS spans_bump_trace_version_update AFTER UPDATE ON spans
BEGIN
    UPDATE traces SET version = version + 1, updated_at = NEW.updated_at WHERE id = NEW.trace_id;
END;

CREATE TABLE IF NOT EXISTS span_events (
    id                  TEXT PRIMARY KEY,
    project_id          TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    trace_id            TEXT NOT NULL REFERENCES traces (id) ON DELETE CASCADE,
    span_id             TEXT NOT NULL,
    event_type          TEXT NOT NULL,
    level               TEXT NOT NULL DEFAULT 'info',
    event_ts            INTEGER,
    server_ingested_at  INTEGER NOT NULL,
    sequence            INTEGER,
    message             TEXT,
    payload             TEXT,
    truncated           INTEGER DEFAULT 0,
    original_size_bytes INTEGER,
    truncation_reason   TEXT,
    idempotency_key     TEXT,
    created_at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_span_events_event_ts ON span_events (event_ts);
CREATE UNIQUE INDEX IF NOT EXISTS idx_span_events_idempotency ON span_events (project_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_span_events_trace_span ON span_events (trace_id, span_id);
