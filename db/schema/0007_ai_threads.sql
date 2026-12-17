-- The conversations of the AI features (#621): a thread holds runs, and a run holds the
-- steps of one answer. Each event of a run's stream is one row of ai_steps, and the
-- event's seq is the row's, so a client that reconnects reads the rows after its last
-- seq. ai_steps is also the transcript that a follow-up question loads.
CREATE TABLE ai_threads (
    id         TEXT    NOT NULL PRIMARY KEY,
    project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    scope_kind TEXT    NOT NULL CHECK (scope_kind IN ('project', 'trace', 'session', 'run')),
    -- The id of the trace, session or engine run; empty for a project.
    scope_id   TEXT    NOT NULL DEFAULT '',
    title      TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_ai_threads_project ON ai_threads (project_id, updated_at DESC);

CREATE TABLE ai_runs (
    id            TEXT    NOT NULL PRIMARY KEY,
    thread_id     TEXT    NOT NULL REFERENCES ai_threads (id) ON DELETE CASCADE,
    mode          TEXT    NOT NULL CHECK (mode IN ('fast', 'pro')),
    status        TEXT    NOT NULL CHECK (status IN ('running', 'done', 'failed', 'cancelled', 'interrupted', 'budget')),
    provider      TEXT    NOT NULL,
    model         TEXT    NOT NULL,
    input_tokens  INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    tool_calls    INTEGER NOT NULL DEFAULT 0,
    bad_citations INTEGER NOT NULL DEFAULT 0,
    egress_bytes  INTEGER NOT NULL DEFAULT 0,
    error         TEXT    NOT NULL DEFAULT '',
    started_at    INTEGER NOT NULL,
    finished_at   INTEGER
) STRICT;

CREATE INDEX idx_ai_runs_thread ON ai_runs (thread_id, started_at);

CREATE TABLE ai_steps (
    run_id          TEXT    NOT NULL REFERENCES ai_runs (id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,
    thread_id       TEXT    NOT NULL,
    -- A tool call has two rows: tool_start, then tool with its result. finish is the last
    -- row of a run.
    kind            TEXT    NOT NULL CHECK (kind IN ('user', 'plan', 'tool_start', 'tool', 'text', 'evidence', 'usage', 'error', 'finish')),
    tool            TEXT    NOT NULL DEFAULT '',
    args_json       TEXT    CHECK (json_valid(args_json)),
    -- The tool result as the model read it, after redaction.
    result_json     TEXT    CHECK (json_valid(result_json)),
    -- The text of the step, or one line about the tool result.
    summary         TEXT    NOT NULL DEFAULT '',
    entity_ids_json TEXT    CHECK (json_valid(entity_ids_json)),
    -- The fields of the event that have no column, such as the token counts of usage.
    data_json       TEXT    CHECK (json_valid(data_json)),
    duration_ms     INTEGER,
    created_at      INTEGER NOT NULL,
    PRIMARY KEY (run_id, seq)
) STRICT;

CREATE INDEX idx_ai_steps_thread ON ai_steps (thread_id);

-- The tokens of every run, by UTC day: the daily token cap reads it.
CREATE TABLE ai_usage_daily (
    day           TEXT    NOT NULL,
    provider      TEXT    NOT NULL,
    model         TEXT    NOT NULL,
    input_tokens  INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    PRIMARY KEY (day, provider, model)
) STRICT;
