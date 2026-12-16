-- The engine v2 call journal (#457, #578) in the platform SQLite file. The engine
-- creates these tables on its first write, not at server start (internal/engine/journal),
-- and sqlite.Migrate records their version as the component "engine" in
-- schema_versions. A file that no engine write touched has none of them. Once a release
-- ships this file, it is immutable: change the schema in a new 0002_<name>.sql.
--
-- The tables keep the names of the design (engine_*). The old engine keeps its tables in
-- the Postgres schema "engine" and has none in this file; the platform has only the
-- engine_* columns of traces, which the old engine's projector writes.
--
-- Types follow db/schema/0001_init.sql: ids are TEXT UUIDv7s that the store generates,
-- times are INTEGER microseconds since the Unix epoch, booleans are INTEGER 0 or 1, and
-- small JSON documents are TEXT that CHECKs json_valid. A *_ref column holds a payload
-- reference, the JSON of the contract's PayloadRef: {"value": <JSON>, "size_bytes": n}
-- for a value of up to 16 KiB, else {"sha256": "<hex>", "size_bytes": n}, whose bytes
-- are in engine_payloads. A ref column skips the json_valid parse, as the platform's
-- payload columns do.
--
-- Only the continua server writes these tables, in the platform store's write
-- transactions (one writer, #578).

CREATE TABLE engine_runs (
    id                 TEXT    NOT NULL PRIMARY KEY,
    project_id         TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    origin             TEXT    NOT NULL CHECK (origin IN ('gateway', 'sdk')),
    name               TEXT    NOT NULL,
    -- With project_id and name, makes a create idempotent.
    run_key            TEXT,
    status             TEXT    NOT NULL CHECK (status IN (
                           'armed', 'open', 'waiting_gate', 'completed', 'failed', 'cancelled')),
    mode               TEXT    NOT NULL CHECK (mode IN ('live', 'replay')),
    -- The run that a fork or replay run replays. A replay run outlives its source.
    source_run_id      TEXT    REFERENCES engine_runs (id) ON DELETE SET NULL,
    -- The last source step of the replay set; NULL is the whole source run.
    replay_through_seq INTEGER,
    -- 1 after "go live" dropped the rest of the replay set.
    replay_released    INTEGER NOT NULL DEFAULT 0 CHECK (replay_released IN (0, 1)),
    -- JSON [{seq, output}]: the results a fork serves in place of the recorded ones;
    -- each output is a payload reference.
    overrides          TEXT    CHECK (json_valid(overrides)),
    -- Groups the runs of the shims of one agent process.
    capture_group      TEXT,
    -- JSON {argv, cwd}: the command that started the agent. No environment value.
    launch             TEXT    CHECK (json_valid(launch)),
    -- The `continua run` process that the run is bound to; the start time, in Unix
    -- milliseconds, tells it apart from a later process with the same pid.
    process_pid        INTEGER,
    process_start_time INTEGER,
    policy_version     INTEGER,
    -- A JSON object that maps each server name to its tools/list result.
    tool_catalog_ref   TEXT,
    -- The run's trace: a run is one trace.
    trace_id           TEXT    NOT NULL UNIQUE REFERENCES traces (id) ON DELETE CASCADE,
    session_id         TEXT    REFERENCES sessions (id) ON DELETE SET NULL,
    output_ref         TEXT,
    error              TEXT,
    last_call_at       INTEGER,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    ended_at           INTEGER,
    UNIQUE (project_id, name, run_key),
    CHECK ((process_pid IS NULL) = (process_start_time IS NULL))
) STRICT;

-- The run list, newest first.
CREATE INDEX idx_engine_runs_project_created ON engine_runs (project_id, created_at DESC, id DESC);
-- The foreign keys' child lookups when a run or a session is deleted.
CREATE INDEX idx_engine_runs_source ON engine_runs (source_run_id);
CREATE INDEX idx_engine_runs_session ON engine_runs (session_id);

CREATE TABLE engine_steps (
    run_id              TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    -- The order of begin in the run, from 1.
    seq                 INTEGER NOT NULL CHECK (seq >= 1),
    -- "{server}/{tool}:{args_hash[0:16]}#{occurrence}" or "{step_name}#{occurrence}".
    step_key            TEXT    NOT NULL,
    -- The caller's pass over the run (one shim process, one SDK attempt) that last took
    -- the step, and the occurrence it counted. A compensation has neither.
    pass_id             TEXT,
    occurrence          INTEGER,
    kind                TEXT    NOT NULL CHECK (kind IN ('mcp', 'tool', 'model', 'step', 'undo')),
    server              TEXT,
    tool                TEXT,
    step_name           TEXT,
    -- SHA-256 of the canonical JSON (RFC 8785) of the arguments, without the paths that
    -- policy ignores.
    args_hash           TEXT,
    effect              TEXT    NOT NULL CHECK (effect IN ('read', 'write')),
    status              TEXT    NOT NULL CHECK (status IN (
                            'awaiting_gate', 'running', 'completed', 'failed', 'in_doubt',
                            'replayed', 'pending', 'abandoned', 'superseded')),
    input_ref           TEXT,
    -- The arguments that went upstream, when a human edited them at a gate.
    effective_input_ref TEXT,
    output_ref          TEXT,
    is_error            INTEGER NOT NULL DEFAULT 0 CHECK (is_error IN (0, 1)),
    error               TEXT,
    attempt             INTEGER NOT NULL DEFAULT 0,
    client_call_id      TEXT,
    jsonrpc_id          TEXT,
    executor_id         TEXT,
    -- The recorded step whose result a replayed step served.
    source_run_id       TEXT,
    source_seq          INTEGER,
    -- 1 when a new pass of the run got this step's recorded result.
    resumed             INTEGER NOT NULL DEFAULT 0 CHECK (resumed IN (0, 1)),
    -- 1 for a model step whose call differed from the recorded one.
    diverged            INTEGER NOT NULL DEFAULT 0 CHECK (diverged IN (0, 1)),
    gate_id             TEXT,
    -- For kind undo: the step it compensates.
    compensates_seq     INTEGER,
    -- The order in which the run's steps completed, from 1. Undo runs in reverse of it.
    completion_order    INTEGER,
    undo_state          TEXT    NOT NULL DEFAULT 'none' CHECK (undo_state IN (
                            'none', 'available', 'manual', 'irreversible', 'queued', 'done', 'failed')),
    -- JSON: the compensator call, resolved when the step completes.
    undo_spec           TEXT    CHECK (json_valid(undo_spec)),
    policy_version      INTEGER,
    policy_rule         TEXT,
    -- The external id of the step's span.
    span_id             TEXT    NOT NULL,
    started_at          INTEGER,
    ended_at            INTEGER,
    PRIMARY KEY (run_id, seq),
    UNIQUE (run_id, step_key),
    UNIQUE (run_id, client_call_id),
    UNIQUE (run_id, compensates_seq),
    UNIQUE (run_id, completion_order)
) STRICT;

-- Replay matching: a run's recorded steps for one server, tool and argument hash.
CREATE INDEX idx_engine_steps_match ON engine_steps (run_id, server, tool, args_hash);
-- The open steps: the start sweep, the running steps of an executor that is gone, and
-- the compensations that wait for an executor. It is not a partial index: SQLite would
-- not use WHERE status IN (...) for a query on one status.
CREATE INDEX idx_engine_steps_status ON engine_steps (status, executor_id);

CREATE TABLE engine_gates (
    id                  TEXT    NOT NULL PRIMARY KEY,
    project_id          TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind                TEXT    NOT NULL CHECK (kind IN ('approval', 'divergence', 'in_doubt')),
    status              TEXT    NOT NULL CHECK (status IN (
                            'pending', 'approved', 'rejected', 'expired', 'cancelled', 'consumed')),
    -- The step that holds the gate. A retried call that adopts the gate becomes its
    -- holder.
    run_id              TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    seq                 INTEGER NOT NULL,
    -- The run that opened the gate; adoption does not change it. It has no foreign key,
    -- so a gate that another run adopted stays when its origin run goes.
    origin_run_id       TEXT    NOT NULL,
    server              TEXT,
    tool                TEXT,
    args_hash           TEXT,
    input_ref           TEXT,
    -- JSON [seq]: for a divergence gate, the recorded steps of the source run that the
    -- call can use.
    candidates          TEXT    CHECK (json_valid(candidates)),
    policy_version      INTEGER,
    policy_rule         TEXT,
    on_timeout          TEXT    NOT NULL CHECK (on_timeout IN ('deny', 'allow')),
    requested_at        INTEGER NOT NULL,
    expires_at          INTEGER NOT NULL,
    -- The decision. Its required columns are all NULL until the first decision.
    decision_id         TEXT,
    verdict             TEXT    CHECK (verdict IN (
                            'approve', 'reject', 'use_recorded', 'supply_result', 'go_live')),
    scope               TEXT    CHECK (scope IN ('once', 'run_tool_args', 'run_tool')),
    edited_input_ref    TEXT,
    supplied_output_ref TEXT,
    candidate_seq       INTEGER,
    comment             TEXT,
    decided_by          TEXT,
    decided_at          INTEGER,
    -- The step that claimed the approved gate.
    consumed_run_id     TEXT,
    consumed_seq        INTEGER,
    CHECK ((decision_id IS NULL AND verdict IS NULL AND scope IS NULL AND decided_by IS NULL
            AND decided_at IS NULL)
        OR (decision_id IS NOT NULL AND verdict IS NOT NULL AND scope IS NOT NULL
            AND decided_by IS NOT NULL AND decided_at IS NOT NULL))
) STRICT;

-- The gate list and count of a project, by status, newest first.
CREATE INDEX idx_engine_gates_project ON engine_gates (project_id, status, requested_at DESC);
-- A run's gates, as holder or as origin.
CREATE INDEX idx_engine_gates_run ON engine_gates (run_id, seq);
CREATE INDEX idx_engine_gates_origin ON engine_gates (origin_run_id);
-- The expiry sweep.
CREATE INDEX idx_engine_gates_pending ON engine_gates (expires_at) WHERE status = 'pending';
-- Adoption: a retried call finds a gate by tool and argument hash.
CREATE INDEX idx_engine_gates_adopt ON engine_gates (server, tool, args_hash, status);

-- Full, untruncated values by content hash. A span keeps only a truncated copy
-- (pkg/truncation); a replay reads the value here.
CREATE TABLE engine_payloads (
    sha256     TEXT    NOT NULL PRIMARY KEY CHECK (length(sha256) = 64),
    size_bytes INTEGER NOT NULL,
    body       BLOB    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

-- The workspace policy, one row per version. The highest version is the active one.
CREATE TABLE engine_policy (
    version    INTEGER NOT NULL PRIMARY KEY CHECK (version >= 1),
    doc        TEXT    NOT NULL CHECK (json_valid(doc)),
    created_at INTEGER NOT NULL
) STRICT;

-- The processes that run calls with the user's environment: a shim, a CLI undo run or
-- an SDK process. An undo with no live shim starts the upstream again from
-- upstream_argv (or upstream_url) and cwd. Continua stores no environment value.
CREATE TABLE engine_executors (
    executor_id   TEXT    NOT NULL PRIMARY KEY,
    kind          TEXT    NOT NULL CHECK (kind IN ('shim', 'cli', 'sdk')),
    server        TEXT,
    -- JSON [string]: the command of a stdio upstream.
    upstream_argv TEXT    CHECK (json_valid(upstream_argv)),
    upstream_url  TEXT,
    cwd           TEXT    NOT NULL,
    -- JSON [{pid, start_time}]: the executor's ancestor processes, parent first.
    pid_chain     TEXT    NOT NULL CHECK (json_valid(pid_chain)),
    -- JSON {name, version}: the MCP clientInfo of the agent.
    client_info   TEXT    CHECK (json_valid(client_info)),
    capture_group TEXT,
    run_id        TEXT    REFERENCES engine_runs (id) ON DELETE SET NULL,
    registered_at INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
) STRICT;

-- The foreign key's child lookup when a run is deleted.
CREATE INDEX idx_engine_executors_run ON engine_executors (run_id);
