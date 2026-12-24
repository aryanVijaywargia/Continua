-- name: ListLargeOutputs :many
-- The calls whose result has at least so many bytes, without inherited ones.
SELECT sources.session, sources.subagent_id, steps.source, steps.seq, steps.request, steps.name, steps.started_at,
       texts.original_bytes, commands.command, commands.normalized, title.text AS title
FROM texts
JOIN steps ON steps.source = texts.source AND steps.seq = texts.n
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
LEFT JOIN texts AS title ON title.source = steps.source AND title.role = 'step_title' AND title.n = steps.seq
WHERE texts.role = 'output' AND texts.original_bytes >= sqlc.arg(least_bytes) AND steps.kind = 'TOOL'
  AND messages.counted_in IS NULL AND sources.session IN (sqlc.slice(sessions))
ORDER BY steps.started_at, steps.source, steps.seq;

-- name: ListArguments :many
-- How often the calls of these MCP tools that worked had each argument. The second condition on the name is that of the index.
SELECT steps.name, CAST(argument.key AS TEXT) AS argument, count(*) AS calls
FROM steps
CROSS JOIN texts ON texts.source = steps.source AND texts.role = 'input' AND texts.n = steps.seq
CROSS JOIN json_each(iif(json_valid(texts.text) AND substr(texts.text, 1, 1) = '{', texts.text, '{}')) AS argument
WHERE steps.name IN (sqlc.slice(names)) AND substr(steps.name, 1, 5) = 'mcp__' AND steps.mark = 'ok'
GROUP BY steps.name, argument.key
ORDER BY steps.name, calls DESC, argument.key;

-- name: ListFailedExtensionCalls :many
-- The calls of skills and MCP servers with an error mark, without inherited ones.
SELECT sources.session, sources.subagent_id, steps.source, steps.seq, steps.request, steps.name, steps.skill, steps.started_at
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.mark = 'error' AND (steps.skill IS NOT NULL OR substr(steps.name, 1, 5) = 'mcp__')
ORDER BY steps.started_at, steps.source, steps.seq;

-- name: SumActivity :many
-- What each of these sessions and its subagents did in each minute, by the model. The model is '' for what is
-- no answer. in_period is 0 for the steps before and after the period, which only say when the
-- agent worked. A step counts for at most longest_us of work, and a question or a refused call only
-- for its start, because the agent waited.
SELECT sources.session,
       CAST(steps.started_at >= CAST(sqlc.arg(period_from) AS INTEGER)
           AND steps.started_at < CAST(sqlc.arg(period_to) AS INTEGER) AS INTEGER) AS in_period,
       CAST(CASE steps.kind WHEN 'LLM' THEN steps.name ELSE '' END AS TEXT) AS model,
       CAST(min(steps.started_at) AS INTEGER) AS started_at,
       CAST(max(min(steps.started_at + CAST(sqlc.arg(longest_us) AS INTEGER),
           CASE WHEN steps.mark IN ('denied', 'hook_blocked') OR steps.name IN ('AskUserQuestion', 'ExitPlanMode', 'request_user_input')
                THEN steps.started_at ELSE coalesce(steps.ended_at, steps.started_at) END)) AS INTEGER) AS ended_at,
       CAST(sum(steps.input_tokens) AS INTEGER) AS input_tokens,
       CAST(sum(steps.cache_write_tokens) AS INTEGER) AS cache_write_tokens,
       CAST(sum(steps.cache_read_tokens) AS INTEGER) AS cache_read_tokens,
       CAST(sum(steps.output_tokens) AS INTEGER) AS output_tokens,
       CAST(coalesce(sum(steps.cost_nanos), 0) AS INTEGER) AS cost_nanos,
       CAST(coalesce(sum(steps.cost_nanos IS NULL AND steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens
           + steps.output_tokens > 0), 0) AS INTEGER) AS unpriced_answers,
       -- What the tokens of the main agent were for, and all of the subagents.
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.setup_tokens END), 0) AS INTEGER) AS setup_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.history_tokens END), 0) AS INTEGER) AS history_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.lost_tokens END), 0) AS INTEGER) AS lost_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.setup_nanos END), 0) AS INTEGER) AS setup_nanos,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.history_nanos END), 0) AS INTEGER) AS history_nanos,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.lost_nanos END), 0) AS INTEGER) AS lost_nanos,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' THEN steps.output_nanos END), 0) AS INTEGER) AS output_nanos,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id <> '' THEN steps.output_tokens END), 0) AS INTEGER) AS subagent_output_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id <> ''
           THEN steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens + steps.output_tokens END), 0) AS INTEGER) AS subagent_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id <> '' THEN steps.cost_nanos END), 0) AS INTEGER) AS subagent_nanos,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' AND steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens > CAST(sqlc.arg(long_context) AS INTEGER)
           THEN steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens + steps.output_tokens END), 0) AS INTEGER) AS long_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id = '' AND steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens > CAST(sqlc.arg(long_context) AS INTEGER)
           THEN steps.cost_nanos END), 0) AS INTEGER) AS long_nanos
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL
  AND steps.started_at >= CAST(sqlc.arg(since) AS INTEGER) AND steps.started_at < CAST(sqlc.arg(before) AS INTEGER)
  -- The list comes last: sqlc gives the parameters after one wrong numbers.
  AND sources.session IN (sqlc.slice(sessions))
GROUP BY sources.session, steps.started_at / 60000000, in_period, model
ORDER BY sources.session, started_at;

-- name: ListRequestSpans :many
-- When the main agent of each session worked, in a period.
SELECT sources.session, requests.started_at, requests.ended_at
FROM requests
JOIN messages ON messages.id = requests.message
JOIN sources ON sources.id = requests.source
WHERE sources.subagent_id = '' AND messages.counted_in IS NULL
  AND requests.ended_at > CAST(sqlc.arg(since) AS INTEGER) AND requests.started_at < CAST(sqlc.arg(before) AS INTEGER)
ORDER BY sources.session, requests.started_at;

-- name: ListSkippedLines :many
SELECT session, CAST(sum(skipped_lines) AS INTEGER) AS lines FROM sources WHERE skipped_lines > 0 GROUP BY session;

-- name: ListRunsOfProgram :many
-- The runs of a program with its subcommand, without inherited ones, the newest first.
SELECT sources.session, sources.subagent_id, steps.source, steps.seq, steps.request, steps.started_at,
       CAST(coalesce(steps.mark, '') AS TEXT) AS mark,
       commands.command, commands.normalized, commands.evidence, commands.error_class,
       commands.check_tool, commands.check_verdict, commands.feeds_pipe
FROM commands
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = commands.source
WHERE commands.program = sqlc.arg(program) AND coalesce(commands.subcommand, '') = CAST(sqlc.arg(subcommand) AS TEXT)
  AND messages.counted_in IS NULL AND sources.session IN (sqlc.slice(sessions))
ORDER BY steps.started_at DESC, steps.source, steps.seq DESC;

-- name: SessionOfSource :one
SELECT sessions.public_id, sources.subagent_id FROM sources JOIN sessions ON sessions.id = sources.session WHERE sources.id = ?;

-- name: HasSharedSessions :one
-- Whether sessions of two projects have the same messages, or can have them.
SELECT CAST(count(DISTINCT coalesce(joined_projects.other, repositories.project, repositories.id, '')) > 1 AS INTEGER)
FROM sessions
LEFT JOIN repositories ON repositories.id = sessions.repository
LEFT JOIN joined_projects ON joined_projects.project = coalesce(repositories.project, repositories.id)
WHERE sessions.shares_messages = 1;

-- name: SearchWords :many
-- The texts of these sessions that have at least one of six words, in lower case; NULL is no word.
-- Bit n of has is 1 when the text has word n + 1. The input of a tool is JSON and has a word with a
-- quote or a backslash only in its escaped form, which is NULL when that is equal. An inherited text
-- counts in the session that owns it.
SELECT sources.session, hits.source, hits.role, hits.n, hits.at,
       coalesce(steps.name, '') AS name, coalesce(steps.kind, '') AS kind, sources.subagent_id, CAST(hits.has AS INTEGER) AS has
FROM (
    SELECT source, role, n, at,
         1 * (coalesce(instr(lower(texts.text), sqlc.narg(word1)), 0) > 0
               OR (CAST(sqlc.narg(escaped1) AS TEXT) IS NOT NULL AND role = 'input' AND instr(lower(texts.text), sqlc.narg(escaped1)) > 0))
         + 2 * (coalesce(instr(lower(texts.text), sqlc.narg(word2)), 0) > 0
               OR (CAST(sqlc.narg(escaped2) AS TEXT) IS NOT NULL AND role = 'input' AND instr(lower(texts.text), sqlc.narg(escaped2)) > 0))
         + 4 * (coalesce(instr(lower(texts.text), sqlc.narg(word3)), 0) > 0
               OR (CAST(sqlc.narg(escaped3) AS TEXT) IS NOT NULL AND role = 'input' AND instr(lower(texts.text), sqlc.narg(escaped3)) > 0))
         + 8 * (coalesce(instr(lower(texts.text), sqlc.narg(word4)), 0) > 0
               OR (CAST(sqlc.narg(escaped4) AS TEXT) IS NOT NULL AND role = 'input' AND instr(lower(texts.text), sqlc.narg(escaped4)) > 0))
         + 16 * (coalesce(instr(lower(texts.text), sqlc.narg(word5)), 0) > 0
               OR (CAST(sqlc.narg(escaped5) AS TEXT) IS NOT NULL AND role = 'input' AND instr(lower(texts.text), sqlc.narg(escaped5)) > 0))
         + 32 * (coalesce(instr(lower(texts.text), sqlc.narg(word6)), 0) > 0
               OR (CAST(sqlc.narg(escaped6) AS TEXT) IS NOT NULL AND role = 'input' AND instr(lower(texts.text), sqlc.narg(escaped6)) > 0)) AS has
    FROM texts WHERE role IN ('title', 'prompt', 'input', 'output') AND state = 'stored'
) AS hits
JOIN sources ON sources.id = hits.source
LEFT JOIN requests ON hits.role = 'prompt' AND requests.source = hits.source AND requests.number = hits.n
LEFT JOIN steps ON hits.role IN ('input', 'output') AND steps.source = hits.source AND steps.seq = hits.n
LEFT JOIN messages ON messages.id = coalesce(requests.message, steps.message)
WHERE hits.has > 0 AND (hits.role = 'title' OR messages.id IS NOT NULL) AND messages.counted_in IS NULL
  AND (hits.role <> 'prompt' OR sources.subagent_id = '')
  AND sources.session IN (sqlc.slice(sessions))
ORDER BY hits.at DESC, hits.source, hits.n;

-- name: ListRunsWith :many
-- The lines with this word in them that ran to their end, without inherited ones.
SELECT sources.session, steps.source, steps.seq, steps.request, steps.started_at, CAST(steps.mark AS TEXT) AS mark,
       CAST(commands.command AS TEXT) AS command, commands.error_class
FROM commands
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = commands.source
WHERE instr(commands.command, CAST(sqlc.arg(word) AS TEXT)) > 0 AND steps.mark IN ('ok', 'error') AND messages.counted_in IS NULL
  AND sources.session IN (sqlc.slice(sessions));

-- name: ListRefusedCommands :many
-- What was not allowed, also in a session that runs. The text can be one that no answer may have.
-- shown is NULL then. A copy in a session that went on from another one is the same refusal.
SELECT sources.session, sources.subagent_id, steps.source, steps.seq, CAST(refused_commands.command AS TEXT) AS command,
       commands.command AS shown, CAST(messages.counted_in IS NOT NULL AS INTEGER) AS copied, steps.started_at, CAST(coalesce(steps.mark, '') AS TEXT) AS mark, commands.error_class
FROM refused_commands
JOIN steps ON steps.source = refused_commands.source AND steps.seq = refused_commands.seq
JOIN messages ON messages.id = steps.message
JOIN commands ON commands.source = refused_commands.source AND commands.seq = refused_commands.seq
JOIN sources ON sources.id = refused_commands.source
WHERE sources.session IN (sqlc.slice(sessions));

-- name: ListUsedExtensions :many
-- What each session used, also with a name that no answer may have.
SELECT DISTINCT sources.session, used_extensions.name, used_extensions.skill
FROM used_extensions
JOIN sources ON sources.id = used_extensions.source;

-- name: HasTextBefore :one
SELECT CAST(EXISTS (SELECT 1 FROM texts WHERE texts.state = 'stored' AND texts.at < CAST(sqlc.arg(before) AS INTEGER))
    OR EXISTS (SELECT 1 FROM checkups WHERE checkups.summary IS NOT NULL AND checkups.at < CAST(sqlc.arg(before) AS INTEGER)) AS INTEGER) AS has;

-- name: ListLastCheckups :many
SELECT * FROM checkups WHERE project = ? ORDER BY at DESC, id DESC LIMIT 2;

-- name: AddCheckup :exec
INSERT INTO checkups (project, at, claims) VALUES (?, ?, ?);

-- name: RepeatCheckup :exec
UPDATE checkups SET claims = ? WHERE id = ?;

-- name: SetSummary :execrows
UPDATE checkups SET summary = ? WHERE id = (SELECT newest.id FROM checkups AS newest WHERE newest.project = sqlc.arg(project) ORDER BY newest.at DESC, newest.id DESC LIMIT 1);
