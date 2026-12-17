-- name: GetProject :one
SELECT * FROM projects WHERE id = $1;

-- name: GetProjectByName :one
SELECT * FROM projects WHERE name = $1;

-- name: ListProjects :many
-- last_trace_at is the sort key of the project's newest trace, read from the top of
-- idx_traces_project_sort_time, or the Unix epoch when the project has no trace (#704).
SELECT p.id, p.name, p.created_at, p.updated_at,
    COALESCE(
        (SELECT COALESCE(t.start_time, t.server_received_at) FROM traces t
         WHERE t.project_id = p.id
         ORDER BY COALESCE(t.start_time, t.server_received_at) DESC
         LIMIT 1),
        'epoch'::timestamptz
    )::timestamptz AS last_trace_at
FROM projects p
ORDER BY p.created_at DESC
LIMIT $1 OFFSET $2;

-- name: CreateProject :one
INSERT INTO projects (name)
VALUES ($1)
RETURNING *;

-- name: GetOrCreateProjectByName :one
-- A concurrent insert of the same name waits for the first one to commit and then
-- takes the update branch, so every caller gets the one row back.
INSERT INTO projects (name)
VALUES ($1)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING *;

-- name: UpdateProject :one
UPDATE projects
SET name = $2, updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: DeleteProject :execrows
DELETE FROM projects WHERE id = $1;
