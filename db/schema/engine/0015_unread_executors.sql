-- The executor that gave the outcome of a step to its agent, while nobody knows whether the agent has
-- it (#907). The poll of an MCP task can come from another executor than that of the step. NULL is
-- the executor of the step.
ALTER TABLE engine_unread_answers ADD COLUMN executor_id TEXT;
