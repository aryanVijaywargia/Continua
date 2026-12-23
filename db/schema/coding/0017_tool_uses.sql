-- How often each session called each tool and ran each command in a quarter of an hour, for the page
-- about tools: it reads these small tables, and not all steps. Like the totals they are computed again
-- after each change (internal/coding/tools.go).

-- The calls of all tools that are no MCP server and no skill. Quarters are as in activity.
CREATE TABLE tool_uses (
    session   INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    quarter   INTEGER NOT NULL,
    name      TEXT    NOT NULL,
    calls     INTEGER NOT NULL,
    -- With an error mark.
    failed    INTEGER NOT NULL,
    -- How long each call took that came to an end, in milliseconds with commas between them, for the
    -- median.
    durations TEXT    NOT NULL,
    PRIMARY KEY (session, quarter, name)
) STRICT, WITHOUT ROWID;

-- The shell commands that ran to an end, without those that a rule, a hook or the system refused.
CREATE TABLE command_uses (
    session            INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    quarter            INTEGER NOT NULL,
    -- The tool of a check. For another command, and for a script that can do more than checks (`make`, a
    -- package script), the program and its subcommand, which is private text.
    name               TEXT    NOT NULL,
    is_check           INTEGER NOT NULL CHECK (is_check IN (0, 1)),
    runs               INTEGER NOT NULL,
    -- A check that failed, whatever its mark is, and another command with an error mark. A search that found nothing, or a
    -- comparison that found a difference, did not fail.
    failed             INTEGER NOT NULL,
    -- The last failed run, or NULL.
    last_failed_at     INTEGER,
    last_failed_source INTEGER NOT NULL,
    last_failed_seq    INTEGER NOT NULL,
    PRIMARY KEY (session, quarter, name, is_check)
) STRICT, WITHOUT ROWID;

-- The row goes when the text of a command does. Here, and not in a query, so that it is so too for an
-- older Continua that still has the file open.
CREATE TRIGGER hide_command_uses AFTER UPDATE OF program ON commands
WHEN OLD.program IS NOT NULL AND NEW.program IS NULL BEGIN
    DELETE FROM command_uses
    WHERE is_check = 0 AND session = (SELECT session FROM sources WHERE id = NEW.source)
      AND quarter = (SELECT started_at / 900000000 FROM steps WHERE source = NEW.source AND seq = NEW.seq);
END;

-- The same as AddToolUses and AddCommandUses in db/platform/queries/coding/tools.sql, for all sessions.
INSERT INTO tool_uses
SELECT sources.session, steps.started_at / 900000000, steps.name, count(*), count(CASE WHEN steps.mark = 'error' THEN 1 END),
       coalesce(group_concat(CASE WHEN steps.mark IN ('ok', 'error') THEN max(steps.ended_at - steps.started_at, 0) / 1000 END), '')
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE messages.counted_in IS NULL AND steps.kind = 'TOOL' AND steps.name <> 'Skill' AND substr(steps.name, 1, 5) <> 'mcp__'
GROUP BY 1, 2, 3;

INSERT INTO command_uses
SELECT ran.session, ran.started_at / 900000000, ran.name, ran.is_check, count(*), sum(ran.has_failed),
       max(CASE WHEN ran.has_failed THEN ran.started_at END),
       CASE WHEN sum(ran.has_failed) > 0 THEN ran.source ELSE 0 END, CASE WHEN sum(ran.has_failed) > 0 THEN ran.seq ELSE 0 END
FROM (
    SELECT sources.session, steps.source, steps.seq, steps.started_at,
           CASE WHEN commands.check_tool IS NULL OR commands.check_tool IN ('make', 'package script')
               THEN trim(commands.program || ' ' || coalesce(commands.subcommand, '')) ELSE commands.check_tool END AS name,
           commands.check_tool IS NOT NULL AND commands.check_tool NOT IN ('make', 'package script') AS is_check,
           CASE WHEN commands.check_tool IS NOT NULL THEN commands.check_verdict IS 'failed'
                WHEN steps.mark <> 'error' OR commands.error_class IS 'no_match' THEN 0
                ELSE NOT (commands.exit_code IS 1
                    AND (commands.program IN ('grep', 'egrep', 'fgrep', 'rg', 'ag', 'ack', 'pgrep', 'diff', 'cmp', 'test', '[')
                         OR commands.program IS 'git' AND coalesce(commands.subcommand, '') IN ('grep', 'diff'))) END AS has_failed
    FROM sources
    JOIN commands ON commands.source = sources.id
    JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
    JOIN messages ON messages.id = steps.message
    WHERE messages.counted_in IS NULL AND steps.mark IN ('ok', 'error')
      AND (commands.error_class IS NOT 'permission' OR commands.check_verdict IS 'failed')
) AS ran
WHERE ran.name <> ''
GROUP BY 1, 2, 3, 4;
