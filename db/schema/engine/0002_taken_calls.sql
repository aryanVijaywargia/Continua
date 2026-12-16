-- The calls of earlier passes whose step a later pass took over (#455): the step has the
-- client_call_id of the new pass, and this table keeps the one it had before. Without it,
-- a begin that the earlier pass repeats late would look like a new call and run again.
CREATE TABLE engine_taken_calls (
    run_id         TEXT    NOT NULL,
    client_call_id TEXT    NOT NULL,
    seq            INTEGER NOT NULL,
    PRIMARY KEY (run_id, client_call_id),
    FOREIGN KEY (run_id, seq) REFERENCES engine_steps (run_id, seq) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

-- The foreign key's child lookup when a run is deleted.
CREATE INDEX idx_engine_taken_calls_step ON engine_taken_calls (run_id, seq);

-- A new pass looks for the step of an earlier pass with its call key and occurrence. An
-- agent can make the same call thousands of times in one run, so the call key alone is
-- not selective.
CREATE INDEX idx_engine_steps_occurrence ON engine_steps (run_id, occurrence, step_key);
-- The steps that hold up further calls with their call key.
CREATE INDEX idx_engine_steps_in_doubt ON engine_steps (run_id, step_key) WHERE status = 'in_doubt';
