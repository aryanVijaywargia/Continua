-- The calls of skills and MCP servers are few of all steps, and the pages about them would read every
-- step to find them.
CREATE INDEX idx_steps_extensions ON steps (started_at)
WHERE skill IS NOT NULL OR substr(name, 1, 5) = 'mcp__';

-- How often stored text was removed. A process keeps what it found in the sessions, and sees with this
-- that another process removed some of them.
ALTER TABLE settings ADD COLUMN removals INTEGER NOT NULL DEFAULT 0;
