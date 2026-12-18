-- The pass of an executor (#735): one life of an agent process, which can open an MCP
-- session, and so an executor, for each call. An executor records its pass when it gets a run
-- of a trace context or of a connection. A new executor of the pass takes the run of the
-- newest one, so all the sessions of one life share their run.
ALTER TABLE engine_executors ADD COLUMN pass_id TEXT;

CREATE INDEX idx_engine_executors_pass ON engine_executors (pass_id, updated_at);
