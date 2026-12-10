-- name: InsertSpanEvent :one
-- Returns no row when the idempotency_key already exists, so the caller can tell a
-- stored event from a deduplicated one. created_at keys the live timeline poll, so it is
-- the write time, for the reason UpsertSpan gives.
INSERT INTO span_events (
    project_id, trace_id, span_id, event_type, level,
    event_ts, sequence, message, payload,
    truncated, original_size_bytes, truncation_reason,
    idempotency_key, created_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, clock_timestamp())
ON CONFLICT (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL
DO NOTHING
RETURNING id;

-- name: ListSpanEventsByTrace :many
SELECT * FROM span_events
WHERE trace_id = sqlc.arg(trace_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(event_ts, server_ingested_at) ASC, sequence NULLS LAST;
