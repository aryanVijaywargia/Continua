-- Engine v2 prototype (#579): the call journal. Created on first engine use, with no
-- migration framework. A throwaway subset of design section 6.1.
CREATE TABLE IF NOT EXISTS engine_runs (
    id                 TEXT    NOT NULL PRIMARY KEY,
    name               TEXT    NOT NULL,
    mode               TEXT    NOT NULL DEFAULT 'live',  -- live | replay
    source_run_id      TEXT    REFERENCES engine_runs (id),
    replay_through_seq INTEGER,                          -- NULL: the whole source
    replay_released    INTEGER NOT NULL DEFAULT 0,       -- "go live" was chosen
    trace_id           TEXT    NOT NULL,                 -- traces.id
    created_at         INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS engine_steps (
    run_id          TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,
    step_key        TEXT    NOT NULL,   -- "{server}/{tool}:{hash16}#n", or "undo:{run}:{seq}"
    kind            TEXT    NOT NULL,   -- mcp | undo
    server          TEXT    NOT NULL,
    tool            TEXT    NOT NULL,
    args_hash       TEXT    NOT NULL,
    effect          TEXT    NOT NULL,   -- read | write
    -- awaiting_gate | running | completed | failed | in_doubt | replayed | pending | superseded
    status          TEXT    NOT NULL,
    input           TEXT    NOT NULL,   -- the arguments, whole
    output          TEXT,               -- the CallToolResult, whole
    is_error        INTEGER NOT NULL DEFAULT 0,
    error           TEXT,
    client_call_id  TEXT,
    executor_id     TEXT,
    attempt         INTEGER NOT NULL DEFAULT 0,
    gate_id         TEXT,
    source_seq      INTEGER,            -- the source step a replayed step used
    completion_ord  INTEGER,            -- order of completion in the run; undo reverses it
    compensates_seq INTEGER,            -- kind = undo
    plan_pos        INTEGER,            -- kind = undo: lower runs first
    undo_state      TEXT    NOT NULL DEFAULT 'none', -- none | available | queued | done
    undo_spec       TEXT,               -- the compensator call, fixed at completion
    span_id         TEXT    NOT NULL,
    started_at      INTEGER NOT NULL,
    ended_at        INTEGER,
    PRIMARY KEY (run_id, seq),
    UNIQUE (run_id, step_key),
    UNIQUE (run_id, client_call_id),
    UNIQUE (run_id, compensates_seq)
) STRICT;

CREATE INDEX IF NOT EXISTS idx_engine_steps_open ON engine_steps (status, kind)
    WHERE status IN ('running', 'pending', 'in_doubt', 'awaiting_gate');

CREATE TABLE IF NOT EXISTS engine_gates (
    id              TEXT    NOT NULL PRIMARY KEY,
    kind            TEXT    NOT NULL,   -- approval | divergence | in_doubt
    run_id          TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,
    server          TEXT    NOT NULL,
    tool            TEXT    NOT NULL,
    args_hash       TEXT    NOT NULL,
    candidates      TEXT,               -- JSON [source seq]; divergence only
    status          TEXT    NOT NULL,   -- pending | approved | rejected | expired | consumed
    requested_at    INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL,
    decision_id     TEXT,
    verdict         TEXT,               -- approve | reject | go_live | use_recorded | supply_result
    candidate_seq   INTEGER,
    supplied_output TEXT,
    comment         TEXT,
    decided_at      INTEGER,
    consumed_run_id TEXT,
    consumed_seq    INTEGER
) STRICT;

CREATE INDEX IF NOT EXISTS idx_engine_gates_adopt ON engine_gates (server, tool, args_hash, status);

CREATE TABLE IF NOT EXISTS engine_policy (
    version    INTEGER NOT NULL PRIMARY KEY,
    doc        TEXT    NOT NULL CHECK (json_valid(doc)),
    created_at INTEGER NOT NULL
) STRICT;
