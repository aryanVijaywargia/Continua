-- How an executor got its run_id (#584): 'fixed' from CONTINUA_RUN_ID or from a `continua run`
-- among its ancestor processes, so no call changes it; 'context' from the trace context of a
-- call; 'connection' for a run that the server opened for calls without a context. NULL
-- without a run_id.
ALTER TABLE engine_executors ADD COLUMN run_binding TEXT
    CHECK (run_binding IN ('fixed', 'context', 'connection'));
UPDATE engine_executors SET run_binding = 'connection' WHERE run_id IS NOT NULL;

-- The run of a `continua run` process, for an executor that has the process in its chain.
CREATE INDEX idx_engine_runs_process ON engine_runs (process_pid, process_start_time)
    WHERE process_pid IS NOT NULL;

-- The denied calls of a pass, also in all its runs: a call that was denied in one run must not
-- run in the next one. It serves the lookups of the index that it replaces.
DROP INDEX idx_engine_denied_calls_pass;
CREATE INDEX idx_engine_denied_calls_pass ON engine_denied_calls (pass_id, run_id, seq);

-- A pass is one life of an agent process, which can open an MCP session, and so an executor,
-- for each call. So a new pass looks for the oldest outcome that each earlier pass left, and
-- not each executor.
DROP INDEX idx_engine_steps_outcome;
CREATE INDEX idx_engine_steps_outcome ON engine_steps (run_id, pass_id, args_hash, tool, step_name, seq)
    WHERE status IN ('completed', 'replayed', 'failed');

-- The steps that a call holds, in any run: an executor that lost the answer to a begin
-- withdraws the call by its client_call_id after the end of its attachment, and does not know
-- the run of the call.
CREATE INDEX idx_engine_steps_call ON engine_steps (client_call_id, executor_id)
    WHERE client_call_id IS NOT NULL;
