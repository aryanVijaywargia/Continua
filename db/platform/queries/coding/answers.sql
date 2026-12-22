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
  AND messages.counted_in IS NULL
ORDER BY steps.started_at, steps.source, steps.seq;

-- name: ListFailedExtensionCalls :many
-- The calls of skills and MCP servers with an error mark, without inherited ones.
SELECT sources.session, sources.subagent_id, steps.source, steps.seq, steps.request, steps.name, steps.skill, steps.started_at
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.mark = 'error' AND (steps.skill IS NOT NULL OR substr(steps.name, 1, 5) = 'mcp__')
ORDER BY steps.started_at, steps.source, steps.seq;

-- name: SumActivity :many
-- What each session did in each quarter of an hour, by the model. The model is '' for what is no
-- answer. The start of each day of any time zone is also the start of a quarter.
SELECT sources.session, steps.started_at / 900000000 AS quarter,
       CAST(CASE steps.kind WHEN 'LLM' THEN steps.name ELSE '' END AS TEXT) AS model,
       CAST(sum(steps.input_tokens) AS INTEGER) AS input_tokens,
       CAST(sum(steps.cache_write_tokens) AS INTEGER) AS cache_write_tokens,
       CAST(sum(steps.cache_read_tokens) AS INTEGER) AS cache_read_tokens,
       CAST(sum(steps.output_tokens) AS INTEGER) AS output_tokens,
       CAST(coalesce(sum(steps.cost_nanos), 0) AS INTEGER) AS cost_nanos,
       CAST(coalesce(sum(steps.cost_nanos IS NULL AND steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens
           + steps.output_tokens > 0), 0) AS INTEGER) AS unpriced_answers
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL
  AND steps.started_at >= CAST(sqlc.arg(since) AS INTEGER) AND steps.started_at < CAST(sqlc.arg(before) AS INTEGER)
GROUP BY sources.session, quarter, model
ORDER BY quarter, sources.session, model;

-- name: ListFirstModelUses :many
-- When each session first got an answer of each model.
SELECT sources.session, steps.name, CAST(min(steps.started_at) AS INTEGER) AS first_at
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.kind = 'LLM'
GROUP BY sources.session, steps.name;

-- name: ListRequestSpans :many
-- When the main agent of each session worked, in a period.
SELECT sources.session, requests.started_at, requests.ended_at
FROM requests
JOIN messages ON messages.id = requests.message
JOIN sources ON sources.id = requests.source
WHERE sources.subagent_id = '' AND messages.counted_in IS NULL
  AND requests.ended_at > CAST(sqlc.arg(since) AS INTEGER) AND requests.started_at < CAST(sqlc.arg(before) AS INTEGER)
ORDER BY requests.started_at, requests.source;

-- name: ReadLimits :one
-- A time of 0 stands for none.
SELECT CAST(coalesce(min(sessions.started_at), 0) AS INTEGER) AS first_at,
       CAST(coalesce(max(sessions.last_activity_at), 0) AS INTEGER) AS last_at,
       CAST(coalesce((SELECT sum(sources.skipped_lines) FROM sources), 0) AS INTEGER) AS skipped_lines
FROM sessions;
