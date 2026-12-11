-- The platform schema on SQLite, ported from the Postgres migrations 000001-000028
-- (#276). internal/store/sqlite.Migrate applies it. Once a release ships this file, it
-- is immutable: change the schema in a new 0002_<name>.sql.
--
-- Types (every table is STRICT, so a value of the wrong type fails the write, such as
-- JSON bound as a Go []byte, which arrives as a BLOB, or a time.Time bound as text):
--   ids          TEXT, a UUIDv7 that the store generates. No default: random v4 keys
--                halve ingest throughput (#447).
--   times        INTEGER microseconds since the Unix epoch, UTC. The store binds them;
--                there is no DEFAULT now().
--   JSON         TEXT. Small JSON columns CHECK json_valid. The payload columns (input,
--                output, payload) hold up to 64 KB, so they skip the per-write parse.
--   tags         TEXT holding a JSON array of strings.
--   cost         REAL (Postgres NUMERIC(12,6) rounded small costs to 0, #373).
--   booleans     INTEGER 0 or 1.
--
-- Left out of the Postgres schema: the payloads table and spans.thinking(_truncated),
-- which nothing writes; the search_vector columns and their GIN indexes, because search
-- on SQLite is an escaped LIKE (#451; an FTS5 table, if one is ever needed, comes in a
-- new migration); and the indexes that duplicate a unique key or another index's
-- leading columns, or that no query uses. TestBaselineMatchesPostgres in
-- internal/store/sqlite lists each difference. spans and span_events have no index on
-- project_id alone: a new file has no sqlite_stat1, and the planner then read a trace
-- through that index. A project delete scans the two tables instead. The three trace
-- indexes that serve the trace-list order are SQLite's own (#450, #451), and so are the
-- two trace columns that keep the span totals incremental (#522).
--
-- Pragmas: Migrate sets auto_vacuum=INCREMENTAL when it creates the file (#471). Each
-- connection sets journal_mode=WAL, foreign_keys=ON, busy_timeout and synchronous
-- (#451). SQLite enforces no foreign key, and so runs no ON DELETE action, on a
-- connection without foreign_keys=ON.

CREATE TABLE projects (
    id         TEXT    NOT NULL PRIMARY KEY,
    name       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX idx_projects_name ON projects (name);

CREATE TABLE ingest_batches (
    id         TEXT    NOT NULL PRIMARY KEY,
    project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    batch_key  TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (project_id, batch_key)
) STRICT;

CREATE TABLE sessions (
    id          TEXT    NOT NULL PRIMARY KEY,
    project_id  TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    external_id TEXT    NOT NULL,
    name        TEXT,
    user_id     TEXT,
    metadata    TEXT    DEFAULT '{}' CHECK (json_valid(metadata)),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX idx_sessions_project_external ON sessions (project_id, external_id);
CREATE INDEX idx_sessions_project_created_id_desc ON sessions (project_id, created_at DESC, id DESC);
CREATE INDEX idx_sessions_user ON sessions (project_id, user_id);

CREATE TABLE traces (
    id                 TEXT    NOT NULL PRIMARY KEY,
    project_id         TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    session_id         TEXT    REFERENCES sessions (id) ON DELETE SET NULL,
    trace_id           TEXT    NOT NULL,
    name               TEXT,
    -- Ranks where name came from; a lower value is stronger (UpsertTrace).
    name_source        INTEGER NOT NULL DEFAULT 0 CHECK (name_source BETWEEN 0 AND 2),
    user_id            TEXT,
    tags               TEXT    DEFAULT '[]' CHECK (json_valid(tags) AND json_type(tags) = 'array'),
    environment        TEXT,
    release            TEXT,
    metadata           TEXT    DEFAULT '{}' CHECK (json_valid(metadata)),
    input              TEXT,
    output             TEXT,
    status             TEXT    NOT NULL DEFAULT 'running',
    start_time         INTEGER,
    end_time           INTEGER,
    server_received_at INTEGER NOT NULL,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    -- Bumped by every trace upsert and, through the triggers below, every span write.
    version            INTEGER DEFAULT 1,

    -- Totals over the trace's spans. The span triggers below keep total_spans, the
    -- token totals, span_cost_sum and failed_spans: each span write adds its change
    -- (#522). RollupTrace derives total_cost, error_count and duration_ms from them
    -- and from the trace's own columns.
    duration_ms      INTEGER,
    total_spans      INTEGER DEFAULT 0,
    total_cost       REAL    DEFAULT 0,
    total_tokens_in  INTEGER NOT NULL DEFAULT 0,
    total_tokens_out INTEGER NOT NULL DEFAULT 0,
    error_count      INTEGER DEFAULT 0,
    -- The sum of the spans' costs, unrounded: rounding each change would drop a cost
    -- below 0.0000005 (#373). total_cost is this sum rounded to 6 decimals.
    span_cost_sum    REAL    NOT NULL DEFAULT 0,
    -- The spans with status failed or error. error_count is this count, or 1 for a
    -- failed trace without a failed span.
    failed_spans     INTEGER NOT NULL DEFAULT 0,

    -- The engine run this trace projects; all NULL on a trace that ingest wrote. The
    -- engine projector writes these (engine/pkg/projection).
    engine_run_id                    TEXT,
    engine_parent_run_id             TEXT,
    engine_root_run_id               TEXT,
    engine_child_key                 TEXT,
    engine_child_depth               INTEGER,
    engine_instance_key              TEXT,
    engine_definition_name           TEXT,
    engine_definition_version        TEXT,
    engine_run_status                TEXT CHECK (engine_run_status IN (
        'queued', 'running', 'waiting', 'suspended', 'quarantined',
        'completed', 'failed', 'cancelled', 'terminated', 'continued_as_new'
    )),
    engine_custom_status             TEXT CHECK (json_valid(engine_custom_status)),
    engine_wait_state                TEXT CHECK (json_valid(engine_wait_state)),
    engine_pending_activity_tasks    INTEGER,
    engine_pending_inbox_items       INTEGER,
    engine_projection_state          TEXT CHECK (engine_projection_state IN (
        'up_to_date', 'catching_up', 'summary_only', 'journal_expired'
    )),
    engine_latest_history_id         INTEGER,
    engine_last_projected_history_id INTEGER,
    engine_projection_updated_at     INTEGER,

    UNIQUE (project_id, trace_id)
) STRICT;

-- The trace lists order by COALESCE(start_time, server_received_at) and id, newest or
-- oldest first. These three indexes hold that order, for a project, a session and a
-- status, so a page reads its rows from an index instead of sorting every trace of the
-- project, session or status. Without the order in the session index, a new file (no
-- sqlite_stat1) read a session's traces through idx_traces_project_time, filtering every
-- trace of the project. Without the order in the status index, a list of a rare status
-- read idx_traces_project_time and filtered every trace of the project: about 100 ms for
-- 10 running traces in 100,000. They replace the Postgres indexes on
-- (project_id, session_id), (project_id, status), start_time and server_received_at.
CREATE INDEX idx_traces_project_session
    ON traces (project_id, session_id, COALESCE(start_time, server_received_at) DESC, id DESC);
CREATE INDEX idx_traces_project_time
    ON traces (project_id, COALESCE(start_time, server_received_at) DESC, id DESC);
CREATE INDEX idx_traces_status
    ON traces (project_id, status, COALESCE(start_time, server_received_at) DESC, id DESC);

CREATE UNIQUE INDEX idx_traces_engine_run_id_unique ON traces (engine_run_id)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_run_id_project ON traces (project_id, engine_run_id)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_parent_run_id_project ON traces (project_id, engine_parent_run_id)
    WHERE engine_parent_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_root_run_id_project ON traces (project_id, engine_root_run_id)
    WHERE engine_root_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_child_key_project ON traces (project_id, engine_child_key)
    WHERE engine_child_key IS NOT NULL;
CREATE INDEX idx_traces_engine_child_depth_project ON traces (project_id, engine_child_depth)
    WHERE engine_child_depth IS NOT NULL;
CREATE INDEX idx_traces_engine_instance_key_project ON traces (project_id, engine_instance_key)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_definition_name_project ON traces (project_id, engine_definition_name)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_definition_version_project ON traces (project_id, engine_definition_version)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_run_status_project ON traces (project_id, engine_run_status)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_projection_state_project ON traces (project_id, engine_projection_state)
    WHERE engine_run_id IS NOT NULL;
CREATE INDEX idx_traces_engine_projection_pending
    ON traces (engine_projection_state, engine_last_projected_history_id, engine_latest_history_id)
    WHERE engine_run_id IS NOT NULL;

CREATE TABLE spans (
    id                         TEXT    NOT NULL PRIMARY KEY,
    project_id                 TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    trace_id                   TEXT    NOT NULL REFERENCES traces (id) ON DELETE CASCADE,
    span_id                    TEXT    NOT NULL,
    parent_span_id             TEXT,
    name                       TEXT    NOT NULL,
    type                       TEXT    NOT NULL DEFAULT 'custom',
    status                     TEXT    NOT NULL DEFAULT 'running',
    status_message             TEXT,
    level                      TEXT    NOT NULL DEFAULT 'default',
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
    total_cost                 REAL    DEFAULT 0,
    metadata                   TEXT    DEFAULT '{}' CHECK (json_valid(metadata)),
    sequence                   INTEGER,
    depth                      INTEGER DEFAULT 0,
    version                    INTEGER DEFAULT 1,
    created_at                 INTEGER NOT NULL,
    updated_at                 INTEGER NOT NULL,
    UNIQUE (trace_id, span_id)
) STRICT;

-- A span write bumps its trace's version, so a reader can tell that the trace changed,
-- and adds its change to the trace's span totals, so a batch's rollup does not read
-- every span of the trace (#522). An upsert that updates fires the UPDATE trigger only.
-- A span's trace_id never changes (the upsert's conflict key holds it). There is no
-- DELETE trigger: in this store only the project cascade deletes spans, and it deletes
-- their trace too. The engine's projection purge deletes the child spans of a trace on
-- Postgres; Phase 3 (#475) decides whether a purge subtracts them (an AFTER DELETE
-- trigger) or keeps the totals from before it. The UPDATE trigger computes each change
-- before it adds it, so an unchanged cost adds exactly 0 and the REAL sum does not
-- drift. db/platform/queries/sqlite/rollups.sql has the full re-aggregate that repairs
-- the totals.
CREATE TRIGGER spans_update_trace_insert AFTER INSERT ON spans
BEGIN
    UPDATE traces
    SET version = version + 1,
        updated_at = max(updated_at, NEW.updated_at),
        total_spans = COALESCE(total_spans, 0) + 1,
        total_tokens_in = total_tokens_in + COALESCE(NEW.prompt_tokens, 0),
        total_tokens_out = total_tokens_out + COALESCE(NEW.completion_tokens, 0),
        span_cost_sum = span_cost_sum + COALESCE(NEW.total_cost, 0),
        failed_spans = failed_spans + (NEW.status IN ('failed', 'error'))
    WHERE id = NEW.trace_id;
END;

CREATE TRIGGER spans_update_trace_update AFTER UPDATE ON spans
BEGIN
    UPDATE traces
    SET version = version + 1,
        updated_at = max(updated_at, NEW.updated_at),
        total_tokens_in = total_tokens_in
            + (COALESCE(NEW.prompt_tokens, 0) - COALESCE(OLD.prompt_tokens, 0)),
        total_tokens_out = total_tokens_out
            + (COALESCE(NEW.completion_tokens, 0) - COALESCE(OLD.completion_tokens, 0)),
        span_cost_sum = span_cost_sum
            + (COALESCE(NEW.total_cost, 0) - COALESCE(OLD.total_cost, 0)),
        failed_spans = failed_spans
            + ((NEW.status IN ('failed', 'error')) - (OLD.status IN ('failed', 'error')))
    WHERE id = NEW.trace_id;
END;

CREATE TABLE span_events (
    id                  TEXT    NOT NULL PRIMARY KEY,
    project_id          TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    trace_id            TEXT    NOT NULL REFERENCES traces (id) ON DELETE CASCADE,
    -- The external id of the event's span.
    span_id             TEXT    NOT NULL,
    event_type          TEXT    NOT NULL,
    level               TEXT    NOT NULL DEFAULT 'info',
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
) STRICT;

CREATE UNIQUE INDEX idx_span_events_idempotency ON span_events (project_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX idx_span_events_trace_span ON span_events (trace_id, span_id);
