-- name: ListAISettings :many
SELECT key, value FROM ai_settings;

-- name: PutAISetting :exec
INSERT INTO ai_settings (key, value, updated_at)
VALUES (sqlc.arg(key), sqlc.arg(value), sqlc.arg(now))
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: DeleteAISetting :exec
DELETE FROM ai_settings WHERE key = ?;
