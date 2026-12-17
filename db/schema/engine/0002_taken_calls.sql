-- A step has the client_call_id of the call that holds it. These two tables keep the other
-- calls that the server answered for a step (#455). Without them, a begin that such a call
-- sends again would look like a new call and run.

-- The calls that had a step until a later pass took it over.
CREATE TABLE engine_taken_calls (
    run_id         TEXT    NOT NULL,
    client_call_id TEXT    NOT NULL,
    pass_id        TEXT    NOT NULL,
    seq            INTEGER NOT NULL,
    PRIMARY KEY (run_id, client_call_id),
    FOREIGN KEY (run_id, seq) REFERENCES engine_steps (run_id, seq) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

-- The passes that had a step, and the foreign key's child lookup when a run is deleted.
CREATE INDEX idx_engine_taken_calls_step ON engine_taken_calls (run_id, seq, pass_id);

-- The calls that were denied because a step was in doubt. A denied call stays denied, and
-- its pass is owed the outcome of the step: an agent that makes the call again must get it,
-- and not run the call beside the one that was in doubt.
CREATE TABLE engine_denied_calls (
    run_id         TEXT    NOT NULL,
    client_call_id TEXT    NOT NULL,
    pass_id        TEXT    NOT NULL,
    seq            INTEGER NOT NULL,
    PRIMARY KEY (run_id, client_call_id),
    FOREIGN KEY (run_id, seq) REFERENCES engine_steps (run_id, seq) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

-- The foreign key's child lookup when a run is deleted.
CREATE INDEX idx_engine_denied_calls_step ON engine_denied_calls (run_id, seq);
CREATE INDEX idx_engine_denied_calls_pass ON engine_denied_calls (run_id, pass_id, seq);

-- The first step of a pass for each call: began is 1 for a step that the pass began itself,
-- and 0 for one whose outcome another call of the pass got, with other arguments. The row
-- stays when a later pass takes the step over.
CREATE TABLE engine_pass_calls (
    run_id    TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    pass_id   TEXT    NOT NULL,
    -- JSON [kind, server, tool, step_name].
    called    TEXT    NOT NULL,
    began     INTEGER NOT NULL CHECK (began IN (0, 1)),
    -- The arguments of the step.
    args_hash TEXT    NOT NULL,
    seq       INTEGER NOT NULL,
    PRIMARY KEY (run_id, pass_id, called, began, args_hash)
) STRICT, WITHOUT ROWID;

-- A new pass looks for the step of an earlier pass with its call key and occurrence. An
-- agent can make the same call thousands of times in one run, so the call key alone is
-- not selective.
CREATE INDEX idx_engine_steps_occurrence ON engine_steps (run_id, occurrence, step_key);
-- It then looks for the oldest outcome that each dead executor left for the call.
CREATE INDEX idx_engine_steps_outcome ON engine_steps (run_id, executor_id, args_hash, tool, step_name, seq)
    WHERE status IN ('completed', 'replayed', 'failed');
-- The steps that can hold up further calls with their call key.
CREATE INDEX idx_engine_steps_open ON engine_steps (run_id, step_key) WHERE status IN ('running', 'in_doubt');
