-- name: ListLastAnswers :many
-- The last answer to each prompt of a session, when it says something about tests, with the prompt.
SELECT steps.source, steps.seq, steps.started_at, CAST(texts.text AS TEXT) AS answer, prompt.text AS prompt
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
JOIN texts ON texts.source = steps.source AND texts.role = 'output' AND texts.n = steps.seq
LEFT JOIN texts AS prompt ON prompt.source = steps.source AND prompt.role = 'prompt' AND prompt.n = steps.request
WHERE sources.session = ? AND sources.subagent_id = '' AND steps.kind = 'LLM' AND messages.counted_in IS NULL
  AND texts.state = 'stored' AND instr(lower(texts.text), 'test') > 0
  AND NOT EXISTS (
      SELECT 1 FROM steps AS later
      JOIN texts AS said ON said.source = later.source AND said.role = 'output' AND said.n = later.seq
      WHERE later.source = steps.source AND later.request = steps.request AND later.kind = 'LLM' AND later.seq > steps.seq)
ORDER BY steps.started_at, steps.seq;

-- name: ListCallsForTests :many
-- The tool calls of a session, also inherited ones, in the order of time. has_history is 1 for one
-- that started a subagent whose steps are here too.
SELECT steps.source, steps.seq, steps.name, steps.is_command, steps.started_at,
       CAST(coalesce(steps.ended_at, steps.started_at) AS INTEGER) AS ended_at, CAST(coalesce(steps.mark, '') AS TEXT) AS mark,
       commands.command, commands.check_tool, commands.check_verdict, commands.ran_nothing,
       CAST(EXISTS (
           SELECT 1 FROM sources AS started
           WHERE started.session = sources.session AND started.subagent_id <> ''
             AND (started.subagent_id = steps.started_subagent OR started.started_by = steps.source_id)) AS INTEGER) AS has_history
FROM sources
JOIN steps ON steps.source = sources.id
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
WHERE sources.session = ? AND steps.kind = 'TOOL'
ORDER BY steps.started_at, steps.source, steps.seq;

-- name: DeleteSaid :exec
-- Without the text of an answer, what was known before is the best that there is.
DELETE FROM said_passed
WHERE said_passed.session = sqlc.arg(session) AND NOT EXISTS (
    SELECT 1 FROM steps
    JOIN messages ON messages.id = steps.message
    JOIN texts ON texts.source = steps.source AND texts.role = 'output' AND texts.n = steps.seq
    WHERE steps.source = said_passed.source AND steps.seq = said_passed.seq AND messages.counted_in IS NULL AND texts.state <> 'stored');

-- name: AddSaid :exec
INSERT INTO said_passed (source, seq, session, at, shown, check_source, check_seq) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: FirstSaidWrongly :one
SELECT source, seq, count(*) OVER () AS times
FROM said_passed
WHERE session = ? AND shown IN ('failed', 'no_tests', 'not_run')
ORDER BY at, source, seq
LIMIT 1;

-- name: ListSaid :many
-- Every answer that says that the tests pass, with what the last test run showed.
SELECT said_passed.session, said_passed.source, said_passed.seq, said_passed.at, said_passed.shown, steps.request,
       commands.command, commands.evidence
FROM said_passed
JOIN steps ON steps.source = said_passed.source AND steps.seq = said_passed.seq
LEFT JOIN commands ON commands.source = said_passed.check_source AND commands.seq = said_passed.check_seq
ORDER BY said_passed.at, said_passed.source, said_passed.seq;
