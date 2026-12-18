-- name: InsertPolicy :one
-- Stores doc as the next version, which makes it the active one.
INSERT INTO engine_policy (version, doc, created_at)
VALUES (
    (SELECT coalesce(max(version), 0) + 1 FROM engine_policy), sqlc.arg(doc), sqlc.arg(created_at)
)
RETURNING *;

-- name: GetActivePolicy :one
SELECT * FROM engine_policy ORDER BY version DESC LIMIT 1;

-- name: GetPolicy :one
SELECT * FROM engine_policy WHERE version = ?;
