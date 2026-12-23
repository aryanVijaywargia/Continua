-- name: DeleteActivity :exec
DELETE FROM activity WHERE session = ?;

-- name: AddActivity :exec
-- What the steps of a session and its subagents that count in it did in each quarter of an hour.
INSERT INTO activity
SELECT sources.session, steps.started_at / 900000000, CASE steps.kind WHEN 'LLM' THEN steps.name ELSE '' END, min(steps.started_at),
       sum(steps.input_tokens), sum(steps.cache_write_tokens), sum(steps.cache_read_tokens), sum(steps.output_tokens),
       coalesce(sum(steps.cost_nanos), 0),
       sum(steps.cost_nanos IS NULL AND steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens + steps.output_tokens > 0)
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND messages.counted_in IS NULL
GROUP BY 1, 2, 3;

-- name: AddStart :exec
-- A session is also there where it started, with its first prompt.
INSERT OR IGNORE INTO activity
SELECT id, started_at / 900000000, '', started_at, 0, 0, 0, 0, 0, 0 FROM sessions WHERE id = ? AND started_at IS NOT NULL;

-- name: ListActivity :many
SELECT * FROM activity WHERE quarter >= CAST(sqlc.arg(since) AS INTEGER) AND quarter < CAST(sqlc.arg(before) AS INTEGER)
ORDER BY session, quarter, model;

-- name: ListFirstUses :many
-- When each session first got an answer of each model.
SELECT session, model, CAST(min(first_at) AS INTEGER) AS first_at FROM activity WHERE model <> '' GROUP BY session, model;

-- name: ListSessionsOfModel :many
SELECT DISTINCT session FROM activity
WHERE model = sqlc.arg(model) AND quarter >= CAST(sqlc.arg(since) AS INTEGER) AND quarter < CAST(sqlc.arg(before) AS INTEGER);

-- name: ListSessionTotals :many
-- As ListSessionRows without a title and a branch, because the texts are large.
SELECT sqlc.embed(sessions),
       project.id AS project_id, project.name AS project_name, project.path AS project_path, project.temporary AS project_temporary,
       repositories.name AS folder_name, repositories.path AS folder_path
FROM sessions
LEFT JOIN repositories ON repositories.id = sessions.repository
LEFT JOIN repositories AS project ON project.id = repositories.project
WHERE sessions.last_activity_at IS NOT NULL
ORDER BY sessions.last_activity_at DESC, sessions.public_id;
