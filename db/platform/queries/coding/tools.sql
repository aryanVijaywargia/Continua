-- name: DeleteToolUses :exec
DELETE FROM tool_uses WHERE session = ?;

-- name: AddToolUses :exec
-- The calls of a session and its subagents that count in it.
INSERT INTO tool_uses
SELECT sources.session, steps.started_at / 900000000, steps.name, count(*), count(CASE WHEN steps.mark = 'error' THEN 1 END),
       coalesce(group_concat(CASE WHEN steps.mark IN ('ok', 'error') THEN max(steps.ended_at - steps.started_at, 0) / 1000 END), '')
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND messages.counted_in IS NULL AND steps.kind = 'TOOL' AND steps.name <> 'Skill' AND substr(steps.name, 1, 5) <> 'mcp__'
GROUP BY 1, 2, 3;

-- name: DeleteCommandUses :exec
DELETE FROM command_uses WHERE session = ?;

-- name: AddCommandUses :exec
-- A line counts as a run of its check, or else of its main command. A check failed when its output or its
-- mark says so, and another command when nothing else in the line can be why it failed. A program that is still a variable of
-- the shell is not known, and does not count. In a group with max(), SQLite takes the other columns from the
-- row that has it.
INSERT INTO command_uses
SELECT ran.session, ran.started_at / 900000000, ran.name, ran.is_check, count(*), sum(ran.has_failed),
       max(CASE WHEN ran.has_failed THEN ran.started_at END),
       CASE WHEN sum(ran.has_failed) > 0 THEN ran.source ELSE 0 END, CASE WHEN sum(ran.has_failed) > 0 THEN ran.seq ELSE 0 END
FROM (
    SELECT sources.session, steps.source, steps.seq, steps.started_at,
           CASE WHEN commands.check_tool IS NULL OR commands.check_tool IN ('make', 'package script')
               THEN trim(commands.program || ' ' || iif(instr(commands.subcommand, '$') > 0, '', coalesce(commands.subcommand, ''))) ELSE commands.check_tool END AS name,
           commands.check_tool IS NOT NULL AND commands.check_tool NOT IN ('make', 'package script') AS is_check,
           CASE WHEN commands.check_tool IS NOT NULL THEN commands.check_verdict IS 'failed'
                WHEN steps.mark <> 'error' OR commands.error_class IS 'no_match' OR commands.main_failed = 0 THEN 0
                ELSE NOT (commands.exit_code IS 1
                    AND (commands.program IN ('grep', 'egrep', 'fgrep', 'rg', 'ag', 'ack', 'pgrep', 'diff', 'cmp', 'test', '[')
                         OR commands.program IS 'git' AND coalesce(commands.subcommand, '') IN ('grep', 'diff'))) END AS has_failed
    FROM sources
    JOIN commands ON commands.source = sources.id
    JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
    JOIN messages ON messages.id = steps.message
    WHERE sources.session = ? AND messages.counted_in IS NULL AND steps.mark IN ('ok', 'error')
      AND (commands.error_class IS NOT 'permission' OR commands.check_verdict IS 'failed')
) AS ran
WHERE ran.name <> '' AND instr(ran.name, '$') = 0
GROUP BY 1, 2, 3, 4;

-- name: ListToolUses :many
SELECT * FROM tool_uses WHERE quarter >= CAST(sqlc.arg(since) AS INTEGER) AND quarter < CAST(sqlc.arg(before) AS INTEGER);

-- name: ListCommandUses :many
SELECT * FROM command_uses WHERE quarter >= CAST(sqlc.arg(since) AS INTEGER) AND quarter < CAST(sqlc.arg(before) AS INTEGER);

-- name: ListSubagentsOf :many
SELECT id, subagent_id FROM sources WHERE id IN (sqlc.slice(sources));
