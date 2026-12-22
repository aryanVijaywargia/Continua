-- name: GetProject :one
SELECT * FROM projects WHERE id = ?;

-- name: GetProjectByName :one
SELECT * FROM projects WHERE name = ?;

-- name: ListProjects :many
-- last_trace_at is the sort key of the project's newest trace, read from the top of
-- idx_traces_project_time, or 0 (the Unix epoch) when the project has no trace (#704).
SELECT p.id, p.name, p.created_at, p.updated_at,
    CAST(COALESCE((SELECT COALESCE(t.start_time, t.server_received_at) FROM traces t
     WHERE t.project_id = p.id
     ORDER BY COALESCE(t.start_time, t.server_received_at) DESC
     LIMIT 1), 0) AS INTEGER) AS last_trace_at
FROM projects p
ORDER BY p.created_at DESC
LIMIT ? OFFSET ?;

-- name: CreateProject :one
INSERT INTO projects (id, name, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(now), sqlc.arg(now))
RETURNING *;

-- name: GetOrCreateProjectByName :one
-- Writes are serialized, so a second insert of the same name runs after the first one
-- commits and takes the update branch: every caller gets the one row back. The id and
-- times of a row that exists stay as they are.
INSERT INTO projects (id, name, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (name) DO UPDATE SET name = excluded.name
RETURNING *;

-- name: UpdateProject :one
UPDATE projects
SET name = sqlc.arg(name), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteOldSpans :execrows
-- Deletes at most limit_count spans that the project's oldest limit_count traces had
-- before the time. CROSS JOIN makes SQLite read those traces first: no index of spans has
-- the project. The totals of a trace that keeps some of its spans do not change.
DELETE FROM spans WHERE rowid IN (
    SELECT s.rowid
    FROM (
        SELECT t.id FROM traces t
        WHERE t.project_id = sqlc.arg(project_id) AND t.created_at < sqlc.arg(before)
        ORDER BY COALESCE(t.start_time, t.server_received_at), t.id
        LIMIT sqlc.arg(limit_count)
    ) AS old
    CROSS JOIN spans s ON s.trace_id = old.id
    WHERE s.created_at < sqlc.arg(before)
    LIMIT sqlc.arg(limit_count)
);

-- name: DeleteOldSpanEvents :execrows
-- As DeleteOldSpans, for the events.
DELETE FROM span_events WHERE rowid IN (
    SELECT e.rowid
    FROM (
        SELECT t.id FROM traces t
        WHERE t.project_id = sqlc.arg(project_id) AND t.created_at < sqlc.arg(before)
        ORDER BY COALESCE(t.start_time, t.server_received_at), t.id
        LIMIT sqlc.arg(limit_count)
    ) AS old
    CROSS JOIN span_events e ON e.trace_id = old.id
    WHERE e.created_at < sqlc.arg(before)
    LIMIT sqlc.arg(limit_count)
);

-- name: DeleteOldEmptyTraces :execrows
-- Deletes those of the project's oldest limit_count traces that have no span and no event
-- from before the time. What a trace got since goes with it. sqlc does not bind an argument
-- inside EXISTS.
DELETE FROM traces WHERE rowid IN (
    SELECT old.rowid
    FROM (
        SELECT t.rowid, t.id FROM traces t
        WHERE t.project_id = sqlc.arg(project_id) AND t.created_at < sqlc.arg(before)
        ORDER BY COALESCE(t.start_time, t.server_received_at), t.id
        LIMIT sqlc.arg(limit_count)
    ) AS old
    WHERE old.id NOT IN (SELECT s.trace_id FROM spans s WHERE s.trace_id = old.id AND s.created_at < sqlc.arg(before))
      AND old.id NOT IN (SELECT e.trace_id FROM span_events e WHERE e.trace_id = old.id AND e.created_at < sqlc.arg(before))
);

-- name: DeleteOldSessions :execrows
DELETE FROM sessions WHERE rowid IN (
    SELECT s.rowid FROM sessions s
    WHERE s.project_id = sqlc.arg(project_id) AND s.created_at < sqlc.arg(before)
    LIMIT sqlc.arg(limit_count)
);

-- name: DeleteOldBatches :execrows
DELETE FROM ingest_batches WHERE rowid IN (
    SELECT b.rowid FROM ingest_batches b
    WHERE b.project_id = sqlc.arg(project_id) AND b.created_at < sqlc.arg(before)
    LIMIT sqlc.arg(limit_count)
);

-- name: DeleteProject :execrows
-- On a connection with foreign_keys=ON the project's batches, sessions, traces, spans and
-- events go with it, and SQLite reads every span and event of the file to find them. The
-- store deletes them first and then runs it with foreign_keys=OFF.
DELETE FROM projects WHERE id = ?;
