-- The calls of skills and MCP servers are few of all steps, and the pages about them would read every
-- step to find them.
CREATE INDEX idx_steps_extensions ON steps (started_at)
WHERE skill IS NOT NULL OR substr(name, 1, 5) = 'mcp__';
