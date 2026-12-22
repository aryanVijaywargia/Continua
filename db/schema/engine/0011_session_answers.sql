-- One agent can have more than one MCP session open, each with its executor (#738, #745).

-- The calls that an executor withdrew: its agent does not get the answer to their begin. The
-- begin can reach the server after the withdrawal, and gets no answer then.
CREATE TABLE engine_withdrawn_calls (
    executor_id    TEXT NOT NULL REFERENCES engine_executors (executor_id) ON DELETE CASCADE,
    client_call_id TEXT NOT NULL,
    PRIMARY KEY (executor_id, client_call_id)
) STRICT, WITHOUT ROWID;

-- The recorded results of writes that a call of a shim got, until the shim says whether the
-- agent got them too. Until then an equal call of another session can be the same call, made
-- again, and does not run.
CREATE TABLE engine_unread_answers (
    run_id         TEXT    NOT NULL,
    seq            INTEGER NOT NULL,
    client_call_id TEXT    NOT NULL,
    PRIMARY KEY (run_id, seq),
    FOREIGN KEY (run_id, seq) REFERENCES engine_steps (run_id, seq) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
