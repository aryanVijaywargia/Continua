-- name: ListLastAnswers :many
-- The last answer to each prompt of a session, when it says something about tests, and when the
-- prompt came.
SELECT steps.source, steps.seq, steps.started_at, CAST(texts.text AS TEXT) AS answer, requests.started_at AS asked_at
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
JOIN texts ON texts.source = steps.source AND texts.role = 'output' AND texts.n = steps.seq
JOIN requests ON requests.source = steps.source AND requests.number = steps.request
WHERE sources.session = sqlc.arg(session) AND sources.subagent_id = '' AND steps.kind = 'LLM' AND messages.counted_in IS NULL
  AND texts.state = 'stored' AND (instr(lower(texts.text), 'test') > 0 OR instr(lower(texts.text), 'suite') > 0)
  AND (steps.source, steps.seq) IN (
      SELECT last.source, max(last.seq)
      FROM sources AS main
      JOIN steps AS last ON last.source = main.id AND last.kind = 'LLM'
      JOIN texts AS said ON said.source = last.source AND said.role = 'output' AND said.n = last.seq
      WHERE main.session = sqlc.arg(session) AND main.subagent_id = ''
      GROUP BY last.source, last.request)
ORDER BY steps.started_at, steps.seq;

-- name: ListCallsForTests :many
-- The tool calls of a session, also inherited ones, in the order of time. has_history is 1 for one
-- that started a subagent whose steps are here too.
SELECT steps.source, steps.seq, steps.name, steps.is_command, steps.started_at,
       steps.ended_at, CAST(coalesce(steps.mark, '') AS TEXT) AS mark,
       commands.command, commands.check_tool, commands.check_verdict, commands.ran_nothing, commands.evidence,
       -- What the hooks of a commit or a push printed.
       CAST(coalesce(output.text, '') AS TEXT) AS hook_output,
       CAST(EXISTS (
           SELECT 1 FROM sources AS started
           WHERE started.session = sources.session AND started.subagent_id <> ''
             AND (started.subagent_id = steps.started_subagent OR started.started_by = steps.source_id)) AS INTEGER) AS has_history
FROM sources
JOIN steps ON steps.source = sources.id
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
LEFT JOIN texts AS output ON output.source = steps.source AND output.role = 'output' AND output.n = steps.seq AND instr(commands.command, 'git') > 0
WHERE sources.session = ? AND steps.kind = 'TOOL'
ORDER BY steps.started_at, steps.source, steps.seq;

-- name: ListPromptsForTests :many
-- When the user sent each prompt of a session, and its text when it is still there.
SELECT requests.started_at, texts.text
FROM sources
JOIN requests ON requests.source = sources.id
LEFT JOIN texts ON texts.source = requests.source AND texts.role = 'prompt' AND texts.n = requests.number AND texts.state = 'stored'
WHERE sources.session = ? AND sources.subagent_id = ''
ORDER BY requests.started_at;

-- name: ListWorkElsewhere :many
-- A session that goes on in a new file has its first work in another one.
SELECT work_elsewhere.at FROM sources JOIN work_elsewhere ON work_elsewhere.source = sources.id WHERE sources.session = sqlc.arg(session)
UNION ALL
SELECT sessions.started_at FROM sessions WHERE sessions.id = sqlc.arg(session) AND sessions.follows_key IS NOT NULL AND sessions.started_at IS NOT NULL;

-- name: ListSaidOfSession :many
SELECT * FROM said_passed WHERE session = ?;

-- name: DeleteSaid :exec
-- Without the text of an answer, what was known before is the best that there is. That is also so
-- while a file is read again from its start: until its step comes, the row waits.
DELETE FROM said_passed
WHERE said_passed.session = sqlc.arg(session) AND EXISTS (
    SELECT 1 FROM steps
    JOIN messages ON messages.id = steps.message
    LEFT JOIN texts ON texts.source = steps.source AND texts.role = 'output' AND texts.n = steps.seq
    WHERE steps.source = said_passed.source AND steps.seq = said_passed.seq
      AND (steps.started_at <> said_passed.at OR messages.counted_in IS NOT NULL OR coalesce(texts.state, 'stored') = 'stored'));

-- name: AddSaid :exec
INSERT INTO said_passed (source, seq, session, at, shown, check_source, check_seq) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: FirstSaidWrongly :one
SELECT said_passed.source, said_passed.seq, count(*) OVER () AS times
FROM said_passed
JOIN steps ON steps.source = said_passed.source AND steps.seq = said_passed.seq
WHERE said_passed.session = ? AND said_passed.shown IN ('failed', 'no_tests', 'not_run')
ORDER BY said_passed.at, said_passed.source, said_passed.seq
LIMIT 1;

-- name: ListSaid :many
-- The answers of these sessions that say that the tests pass, with what the last test run showed.
SELECT said_passed.session, said_passed.source, said_passed.seq, said_passed.at, said_passed.shown, steps.request,
       commands.command, commands.evidence
FROM said_passed
JOIN steps ON steps.source = said_passed.source AND steps.seq = said_passed.seq
LEFT JOIN commands ON commands.source = said_passed.check_source AND commands.seq = said_passed.check_seq
WHERE said_passed.session IN (sqlc.slice(sessions))
ORDER BY said_passed.at, said_passed.source, said_passed.seq;
