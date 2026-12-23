-- The executor that gave the outcome of a step to its agent, while nobody knows whether the agent has
-- it (#907). The poll of an MCP task can come from another executor than that of the step. NULL is
-- the executor of the step.
ALTER TABLE engine_unread_answers ADD COLUMN executor_id TEXT;

-- When the executor said that its agent has the outcome. For a moment after that the agent can still
-- have cancelled the call before it read the answer. NULL is for an answer that is still unread. The
-- journal deletes a row some seconds after this time.
ALTER TABLE engine_unread_answers ADD COLUMN read_at INTEGER;
