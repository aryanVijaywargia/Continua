-- name: PutPayload :exec
-- A payload with the same hash has the same bytes: the first one stays.
INSERT INTO engine_payloads (sha256, size_bytes, body, created_at)
VALUES (sqlc.arg(sha256), sqlc.arg(size_bytes), sqlc.arg(body), sqlc.arg(created_at))
ON CONFLICT (sha256) DO NOTHING;

-- name: GetPayload :one
SELECT body FROM engine_payloads WHERE sha256 = ?;
