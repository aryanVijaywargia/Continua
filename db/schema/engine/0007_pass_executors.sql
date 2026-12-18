-- The pass of an executor (#735): one life of an agent process, which can open an MCP
-- session, and so an executor, for each call. An executor records its pass when it gets a run
-- of a trace context or of a connection. A new executor of the pass takes the run of the
-- newest one, so all the sessions of one life share their run.
ALTER TABLE engine_executors ADD COLUMN pass_id TEXT;

CREATE INDEX idx_engine_executors_pass ON engine_executors (pass_id, updated_at);

-- The traces that a run took in after its own (#735): a call with a trace that no run has can
-- stay in the run of its connection. A later call with that trace finds the run by it, also
-- after the idle time of the connection.
CREATE TABLE engine_run_traces (
    project_id        TEXT NOT NULL,
    external_trace_id TEXT NOT NULL,
    run_id            TEXT NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    PRIMARY KEY (project_id, external_trace_id)
);

CREATE INDEX idx_engine_run_traces_run ON engine_run_traces (run_id);
