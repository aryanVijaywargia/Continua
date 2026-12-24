-- name: ListFirstRequests :many
-- The first prompt of each of these sessions, when a person typed it, and its text is stored with nothing cut or masked.
SELECT sources.session, sources.id AS source, requests.started_at, requests.ended_at, CAST(texts.text AS TEXT) AS prompt
FROM requests
JOIN messages ON messages.id = requests.message
JOIN sources ON sources.id = requests.source
JOIN texts ON texts.source = requests.source AND texts.role = 'prompt' AND texts.n = requests.number
WHERE requests.number = 1 AND requests.typed = 1 AND messages.counted_in IS NULL AND sources.subagent_id = ''
  AND texts.state = 'stored' AND texts.cut = 0 AND texts.masked = 0 AND sources.session IN (sqlc.slice(sessions))
ORDER BY requests.started_at DESC, sources.id DESC;

-- name: ListCheckedSessions :many
-- Which of these sessions had a test, build or lint that passed.
SELECT DISTINCT sources.session
FROM sources
JOIN commands ON commands.source = sources.id AND commands.check_verdict = 'passed'
WHERE sources.session IN (sqlc.slice(sessions));

-- name: ListStepsOfFirstRequest :many
-- What the agent did for the first request of a session, with what its subagents did in that time.
SELECT steps.kind, steps.name, steps.is_command, CAST(coalesce(steps.mark, '') AS TEXT) AS mark,
       commands.command, commands.check_verdict
FROM sources
JOIN steps ON steps.source = sources.id
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
WHERE sources.session = sqlc.arg(session)
  AND (sources.subagent_id = '' AND steps.request = 1
    OR sources.subagent_id <> '' AND steps.started_at >= sqlc.arg(started_at)
        AND steps.started_at <= sqlc.arg(ended_at))
ORDER BY steps.started_at, steps.source, steps.seq;
