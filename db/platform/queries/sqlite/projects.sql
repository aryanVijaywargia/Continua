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

-- name: DeleteProject :execrows
-- The project's batches, sessions, traces, spans and events go with it, on a connection
-- with foreign_keys=ON.
DELETE FROM projects WHERE id = ?;
