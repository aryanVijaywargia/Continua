-- name: InsertSpanEvent :one
-- Returns no row (sql.ErrNoRows) when the idempotency_key already exists, so the caller
-- can tell a stored event from a deduplicated one. The caller binds the write time to
-- now; created_at keys the live timeline poll, for the reason UpsertSpan gives.
INSERT INTO span_events (
    id, project_id, trace_id, span_id, event_type, level,
    event_ts, sequence, message, payload,
    truncated, original_size_bytes, truncation_reason,
    idempotency_key, server_ingested_at, created_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(trace_id), sqlc.arg(span_id),
    sqlc.arg(event_type), sqlc.arg(level), sqlc.narg(event_ts), sqlc.narg(sequence),
    sqlc.narg(message), sqlc.narg(payload), sqlc.narg(truncated), sqlc.narg(original_size_bytes),
    sqlc.narg(truncation_reason), sqlc.narg(idempotency_key), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL
DO NOTHING
RETURNING id;

-- name: ListSpanEventsByTrace :many
SELECT * FROM span_events
WHERE trace_id = sqlc.arg(trace_id)
  AND project_id = sqlc.arg(project_id)
ORDER BY COALESCE(event_ts, server_ingested_at) ASC, sequence NULLS LAST;
