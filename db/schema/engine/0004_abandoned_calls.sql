-- engine_pass_calls gets a row for each step of a call, and no longer only for the first one
-- (#150). A pass that abandons a step did not run it, so the row of that step goes. The
-- pass is on its own for the call only while it has another step that it began itself.
CREATE TABLE engine_pass_calls_of_steps (
    run_id    TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    pass_id   TEXT    NOT NULL,
    -- JSON [kind, server, tool, step_name].
    called    TEXT    NOT NULL,
    -- 1 for a step that the pass began itself and did not abandon, and 0 for one whose
    -- outcome another call of the pass got, with other arguments.
    began     INTEGER NOT NULL CHECK (began IN (0, 1)),
    -- The arguments of the step.
    args_hash TEXT    NOT NULL,
    seq       INTEGER NOT NULL,
    PRIMARY KEY (run_id, pass_id, called, began, args_hash, seq)
) STRICT, WITHOUT ROWID;

INSERT INTO engine_pass_calls_of_steps (run_id, pass_id, called, began, args_hash, seq)
SELECT run_id, pass_id, called, began, args_hash, seq FROM engine_pass_calls;

DROP TABLE engine_pass_calls;
ALTER TABLE engine_pass_calls_of_steps RENAME TO engine_pass_calls;
