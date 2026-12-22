-- The MCP sessions of one agent can each have a run (#801). Before a write runs, the engine looks
-- for an equal write of the pass in its other runs, which the agent can have cancelled.
CREATE INDEX idx_engine_pass_calls_pass ON engine_pass_calls (pass_id, called, args_hash);
