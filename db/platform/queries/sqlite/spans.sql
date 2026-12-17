-- name: ListSpanSummariesByTrace :many
-- Reads no payload column (input, output, metadata), so the cost of a list read does
-- not grow with payload size.
SELECT
    id, trace_id, span_id, parent_span_id, name, type, status, status_message,
    start_time, end_time, duration_ms,
    input IS NOT NULL AS has_input,
    input_truncated, input_original_size_bytes, input_truncation_reason,
    output IS NOT NULL AS has_output,
    output_truncated, output_original_size_bytes, output_truncation_reason,
    model, provider, prompt_tokens, completion_tokens, total_cost, created_at, updated_at
FROM spans
WHERE trace_id = sqlc.arg(trace_id)
  AND project_id = sqlc.arg(project_id)
ORDER BY COALESCE(start_time, server_received_at) ASC, sequence NULLS LAST;

-- name: GetSpanPayload :one
SELECT input, output, metadata FROM spans
WHERE id = sqlc.arg(id)
  AND trace_id = sqlc.arg(trace_id)
  AND project_id = sqlc.arg(project_id);

-- name: CreateSpan :one
-- The caller binds id, server_received_at, created_at and updated_at, which Postgres
-- fills from column defaults.
INSERT INTO spans (
    id, project_id, trace_id, span_id, parent_span_id, name, type,
    status, status_message, level, start_time, end_time,
    input, input_truncated, input_original_size_bytes, input_truncation_reason,
    output, output_truncated, output_original_size_bytes, output_truncation_reason,
    model, provider, prompt_tokens, completion_tokens, total_tokens, total_cost,
    metadata, sequence, depth, server_received_at, created_at, updated_at
)
VALUES (
    ?, ?, ?, ?, ?, ?, ?,
    ?, ?, ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?, ?, ?, ?, ?,
    ?, ?, ?, ?, ?, ?
)
RETURNING *;

-- name: UpsertSpan :one
-- Upsert span with patch semantics: NULL values don't overwrite existing. ../spans.sql
-- explains each rule; this port keeps them. A start_time at or before 0001-01-01
-- (-62135596800000000 microseconds, Go's zero time) counts as no start time, as there.
-- A duration is in milliseconds, rounded half away from zero as Postgres rounds a
-- numeric to a bigint, in integer arithmetic: a REAL quotient loses digits past 2^53
-- microseconds.
--
-- The two fixes of #552, as in ../spans.sql:
-- - The INSERT writes duration_ms, so a span sent in one record gets the duration that
--   a second identical record would give it.
-- - A stored NULL metadata merges as an empty object (json_each(NULL) has no rows), so
--   it does not drop the metadata of later records. The merge is otherwise
--   `COALESCE(spans.metadata, '{}') || excluded.metadata`: shallow, and the incoming
--   keys win (traces.sql UpsertTrace has the same merge). Ingest writes metadata
--   through processPayload, which keeps a JSON object or writes {"_truncated":true},
--   so both sides are objects.
--
-- The caller binds the write time to now. created_at and updated_at key the live
-- timeline poll, and the SQLite write transaction excludes other writers, so a batch
-- that commits later binds a later time. updated_at never moves back, as in the span
-- triggers that bump the trace.
INSERT INTO spans (
    id, project_id, trace_id, span_id, parent_span_id, name, type,
    status, status_message, level, start_time, end_time, duration_ms,
    input, input_truncated, input_original_size_bytes, input_truncation_reason,
    output, output_truncated, output_original_size_bytes, output_truncation_reason,
    model, provider, prompt_tokens, completion_tokens, total_tokens, total_cost,
    metadata, sequence, depth, server_received_at, created_at, updated_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(trace_id), sqlc.arg(span_id),
    sqlc.narg(parent_span_id), sqlc.arg(name), sqlc.arg(type),
    sqlc.arg(status), sqlc.narg(status_message), sqlc.arg(level),
    sqlc.arg(start_time), sqlc.narg(end_time),
    CASE
        WHEN sqlc.narg(end_time) IS NOT NULL AND sqlc.arg(start_time) > -62135596800000000
        THEN (sqlc.narg(end_time) - sqlc.arg(start_time)
              + CASE WHEN sqlc.narg(end_time) >= sqlc.arg(start_time) THEN 500 ELSE -500 END) / 1000
    END,
    sqlc.narg(input), sqlc.narg(input_truncated), sqlc.narg(input_original_size_bytes),
    sqlc.narg(input_truncation_reason),
    sqlc.narg(output), sqlc.narg(output_truncated), sqlc.narg(output_original_size_bytes),
    sqlc.narg(output_truncation_reason),
    sqlc.narg(model), sqlc.narg(provider), sqlc.narg(prompt_tokens), sqlc.narg(completion_tokens),
    sqlc.narg(total_tokens), sqlc.narg(total_cost),
    sqlc.narg(metadata), sqlc.narg(sequence), sqlc.narg(depth),
    sqlc.arg(now), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (trace_id, span_id) DO UPDATE SET
    parent_span_id = COALESCE(excluded.parent_span_id, spans.parent_span_id),
    name = excluded.name,
    type = CASE WHEN excluded.type = 'default' THEN spans.type ELSE excluded.type END,
    status = CASE
        WHEN spans.status IN ('failed', 'error') THEN spans.status
        WHEN excluded.status = 'running' THEN spans.status
        ELSE excluded.status
    END,
    status_message = COALESCE(excluded.status_message, spans.status_message),
    level = CASE WHEN excluded.level = 'default' THEN spans.level ELSE excluded.level END,
    -- The earliest start and the latest end, and the duration between them. A SET
    -- expression reads the stored row only, so one row-value subquery merges the times
    -- once and derives the duration from the merged values. Where Postgres uses LEAST
    -- and GREATEST, which skip a NULL, min and max return NULL, and the COALESCE around
    -- them takes the one value that is set.
    (start_time, end_time, duration_ms) = (
        SELECT
            COALESCE(merged.start_time, spans.start_time),
            merged.end_time,
            CASE
                WHEN merged.start_time IS NOT NULL AND merged.end_time IS NOT NULL
                THEN (merged.end_time - merged.start_time
                      + CASE WHEN merged.end_time >= merged.start_time THEN 500 ELSE -500 END) / 1000
                ELSE spans.duration_ms
            END
        FROM (
            SELECT
                COALESCE(min(times.old_start, times.new_start), times.old_start, times.new_start) AS start_time,
                COALESCE(max(spans.end_time, excluded.end_time), spans.end_time, excluded.end_time) AS end_time
            FROM (
                SELECT
                    CASE WHEN spans.start_time > -62135596800000000 THEN spans.start_time END AS old_start,
                    CASE WHEN excluded.start_time > -62135596800000000 THEN excluded.start_time END AS new_start
            ) AS times
        ) AS merged
    ),
    -- A payload's truncation state travels with the payload: a patch without one keeps
    -- the stored state, and a new payload replaces all of it.
    input = COALESCE(excluded.input, spans.input),
    input_truncated = CASE WHEN excluded.input IS NULL THEN spans.input_truncated ELSE excluded.input_truncated END,
    input_original_size_bytes = CASE WHEN excluded.input IS NULL THEN spans.input_original_size_bytes ELSE excluded.input_original_size_bytes END,
    input_truncation_reason = CASE WHEN excluded.input IS NULL THEN spans.input_truncation_reason ELSE excluded.input_truncation_reason END,
    output = COALESCE(excluded.output, spans.output),
    output_truncated = CASE WHEN excluded.output IS NULL THEN spans.output_truncated ELSE excluded.output_truncated END,
    output_original_size_bytes = CASE WHEN excluded.output IS NULL THEN spans.output_original_size_bytes ELSE excluded.output_original_size_bytes END,
    output_truncation_reason = CASE WHEN excluded.output IS NULL THEN spans.output_truncation_reason ELSE excluded.output_truncation_reason END,
    model = COALESCE(excluded.model, spans.model),
    provider = COALESCE(excluded.provider, spans.provider),
    prompt_tokens = COALESCE(excluded.prompt_tokens, spans.prompt_tokens),
    completion_tokens = COALESCE(excluded.completion_tokens, spans.completion_tokens),
    total_tokens = COALESCE(excluded.total_tokens, spans.total_tokens),
    total_cost = COALESCE(excluded.total_cost, spans.total_cost),
    metadata = CASE
        WHEN excluded.metadata IS NOT NULL THEN (
            SELECT json_group_object(
                merged.key,
                CASE WHEN merged.from_incoming
                    THEN excluded.metadata -> merged.path
                    ELSE spans.metadata -> merged.path
                END
            )
            FROM (
                SELECT keys.key, keys.fullkey AS path, max(keys.from_incoming) AS from_incoming
                FROM (
                    SELECT key, fullkey, 0 AS from_incoming FROM json_each(spans.metadata)
                    UNION ALL
                    SELECT key, fullkey, 1 AS from_incoming FROM json_each(excluded.metadata)
                ) AS keys
                GROUP BY keys.key
            ) AS merged
        )
        ELSE spans.metadata
    END,
    sequence = COALESCE(excluded.sequence, spans.sequence),
    depth = COALESCE(excluded.depth, spans.depth),
    updated_at = max(spans.updated_at, excluded.updated_at),
    version = spans.version + 1
-- The engine journal owns the span of a step (#455). Nothing changes then, and the query
-- returns no row.
WHERE spans.engine_owned = 0
RETURNING *;
