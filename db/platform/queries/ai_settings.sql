-- name: ListAISettings :many
SELECT key, value FROM ai_settings;

-- name: PutAISetting :exec
INSERT INTO ai_settings (key, value)
VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW();

-- name: DeleteAISetting :exec
DELETE FROM ai_settings WHERE key = $1;
