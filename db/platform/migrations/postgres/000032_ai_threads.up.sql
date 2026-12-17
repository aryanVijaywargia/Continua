-- The conversations of the AI features (#621), as db/schema holds them on SQLite. The
-- *_json columns are TEXT: the server only stores them and reads them back, and JSONB
-- refuses a document with \u0000 in it.
CREATE TABLE ai_threads (
    id         UUID        PRIMARY KEY,
    project_id UUID        NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    scope_kind TEXT        NOT NULL CHECK (scope_kind IN ('project', 'trace', 'session', 'run')),
    scope_id   TEXT        NOT NULL DEFAULT '',
    title      TEXT        NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_ai_threads_project ON ai_threads (project_id, updated_at DESC);

CREATE TABLE ai_runs (
    id            UUID        PRIMARY KEY,
    thread_id     UUID        NOT NULL REFERENCES ai_threads (id) ON DELETE CASCADE,
    mode          TEXT        NOT NULL CHECK (mode IN ('fast', 'pro')),
    status        TEXT        NOT NULL CHECK (status IN ('running', 'done', 'failed', 'cancelled', 'interrupted', 'budget')),
    provider      TEXT        NOT NULL,
    model         TEXT        NOT NULL,
    input_tokens  BIGINT      NOT NULL DEFAULT 0,
    output_tokens BIGINT      NOT NULL DEFAULT 0,
    tool_calls    BIGINT      NOT NULL DEFAULT 0,
    bad_citations BIGINT      NOT NULL DEFAULT 0,
    egress_bytes  BIGINT      NOT NULL DEFAULT 0,
    error         TEXT        NOT NULL DEFAULT '',
    started_at    TIMESTAMPTZ NOT NULL,
    finished_at   TIMESTAMPTZ
);

CREATE INDEX idx_ai_runs_thread ON ai_runs (thread_id, started_at);

CREATE TABLE ai_steps (
    run_id          UUID        NOT NULL REFERENCES ai_runs (id) ON DELETE CASCADE,
    seq             BIGINT      NOT NULL,
    thread_id       UUID        NOT NULL,
    kind            TEXT        NOT NULL CHECK (kind IN ('user', 'plan', 'tool_start', 'tool', 'text', 'evidence', 'usage', 'error', 'finish')),
    tool            TEXT        NOT NULL DEFAULT '',
    args_json       TEXT,
    result_json     TEXT,
    summary         TEXT        NOT NULL DEFAULT '',
    entity_ids_json TEXT,
    data_json       TEXT,
    duration_ms     BIGINT,
    created_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (run_id, seq)
);

CREATE INDEX idx_ai_steps_thread ON ai_steps (thread_id);

CREATE TABLE ai_usage_daily (
    day           TEXT   NOT NULL,
    provider      TEXT   NOT NULL,
    model         TEXT   NOT NULL,
    input_tokens  BIGINT NOT NULL,
    output_tokens BIGINT NOT NULL,
    PRIMARY KEY (day, provider, model)
);
