-- name: GetProject :one
SELECT * FROM projects WHERE id = ?;

-- name: GetProjectByName :one
SELECT * FROM projects WHERE name = ?;

-- name: ListProjects :many
SELECT * FROM projects
ORDER BY created_at DESC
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
