-- Two things that an answer must know also when it can't say the text. A connection that hides text
-- does it with temporary views in the place of tables (internal/coding/hiding.go), and a view of
-- the file does not see those. So no text from these two goes into an answer.

-- What the user, a rule, a hook or the system did not let an agent run.
CREATE VIEW refused_commands AS
SELECT commands.source, commands.seq, commands.command
FROM commands
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
WHERE commands.command IS NOT NULL AND (steps.mark IN ('denied', 'hook_blocked') OR commands.error_class = 'permission');

-- The skills and the tools of MCP servers that each history file used.
CREATE VIEW used_extensions AS
SELECT DISTINCT source, name, skill FROM steps WHERE skill IS NOT NULL OR substr(name, 1, 5) = 'mcp__';
