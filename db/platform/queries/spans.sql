-- name: GetSpanByExternalID :one
SELECT * FROM spans WHERE trace_id = $1 AND span_id = $2;

-- name: ListSpansByTrace :many
SELECT * FROM spans
WHERE trace_id = sqlc.arg(trace_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(start_time, server_received_at) ASC, sequence NULLS LAST;

-- name: ListSpanSummariesByTrace :many
-- Reads no payload column (input, output, thinking, metadata, search_vector),
-- so the cost of a list read does not grow with payload size.
SELECT
    id, trace_id, span_id, parent_span_id, name, type, status, status_message,
    start_time, end_time, duration_ms,
    (input IS NOT NULL)::boolean AS has_input,
    input_truncated, input_original_size_bytes, input_truncation_reason,
    (output IS NOT NULL)::boolean AS has_output,
    output_truncated, output_original_size_bytes, output_truncation_reason,
    model, provider, prompt_tokens, completion_tokens, total_cost, created_at, updated_at
FROM spans
WHERE trace_id = sqlc.arg(trace_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(start_time, server_received_at) ASC, sequence NULLS LAST;

-- name: GetSpanPayload :one
SELECT input, output, metadata FROM spans
WHERE id = sqlc.arg(id)
  AND trace_id = sqlc.arg(trace_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid);

-- name: CreateSpan :one
INSERT INTO spans (
    project_id, trace_id, span_id, parent_span_id, name, type,
    status, status_message, level, start_time, end_time,
    input, input_truncated, input_original_size_bytes, input_truncation_reason,
    output, output_truncated, output_original_size_bytes, output_truncation_reason,
    model, provider, prompt_tokens, completion_tokens, total_tokens, total_cost,
    metadata, sequence, depth
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14, $15,
    $16, $17, $18, $19,
    $20, $21, $22, $23, $24, $25,
    $26, $27, $28
)
RETURNING *;

-- name: UpsertSpan :one
-- Upsert span with patch semantics: NULL values don't overwrite existing.
-- The ingest defaults for an absent value (type and level 'default', status 'running')
-- never replace a stored value either, so a late start record or a partial patch cannot
-- reopen a settled span or reset its kind and level. 'failed'/'error' is never downgraded.
--
-- created_at and updated_at key the live timeline poll, so they are the write time
-- (clock_timestamp()), not the transaction start (NOW()). Ingest writes a span only while
-- it holds the trace's row lock, so a batch that commits later stamps later times than
-- every row a poll can already have seen, even when its transaction began first.
INSERT INTO spans (
    project_id, trace_id, span_id, parent_span_id, name, type,
    status, status_message, level, start_time, end_time,
    input, input_truncated, input_original_size_bytes, input_truncation_reason,
    output, output_truncated, output_original_size_bytes, output_truncation_reason,
    model, provider, prompt_tokens, completion_tokens, total_tokens, total_cost,
    metadata, sequence, depth, created_at, updated_at
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14, $15,
    $16, $17, $18, $19,
    $20, $21, $22, $23, $24, $25,
    $26, $27, $28, clock_timestamp(), clock_timestamp()
)
ON CONFLICT (trace_id, span_id) DO UPDATE SET
    parent_span_id = COALESCE(EXCLUDED.parent_span_id, spans.parent_span_id),
    name = COALESCE(EXCLUDED.name, spans.name),
    type = CASE WHEN EXCLUDED.type = 'default' THEN spans.type ELSE EXCLUDED.type END,
    status = CASE
        WHEN spans.status IN ('failed', 'error') THEN spans.status
        WHEN EXCLUDED.status = 'running' THEN spans.status
        ELSE EXCLUDED.status
    END,
    status_message = COALESCE(EXCLUDED.status_message, spans.status_message),
    level = CASE WHEN EXCLUDED.level = 'default' THEN spans.level ELSE EXCLUDED.level END,
    -- Use LEAST/GREATEST for time merging to handle out-of-order updates correctly
    start_time = COALESCE(
        LEAST(
            CASE
                WHEN spans.start_time <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                ELSE spans.start_time
            END,
            CASE
                WHEN $10::timestamptz <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                ELSE $10::timestamptz
            END
        ),
        CASE
            WHEN spans.start_time <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
            ELSE spans.start_time
        END,
        CASE
            WHEN $10::timestamptz <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
            ELSE $10::timestamptz
        END,
        spans.start_time
    ),
    end_time = COALESCE(
        GREATEST(spans.end_time, $11),
        spans.end_time,
        $11
    ),
    -- A payload's truncation state travels with the payload: a patch without one keeps
    -- the stored state, and a new payload replaces all of it.
    input = COALESCE(EXCLUDED.input, spans.input),
    input_truncated = CASE WHEN EXCLUDED.input IS NULL THEN spans.input_truncated ELSE EXCLUDED.input_truncated END,
    input_original_size_bytes = CASE WHEN EXCLUDED.input IS NULL THEN spans.input_original_size_bytes ELSE EXCLUDED.input_original_size_bytes END,
    input_truncation_reason = CASE WHEN EXCLUDED.input IS NULL THEN spans.input_truncation_reason ELSE EXCLUDED.input_truncation_reason END,
    output = COALESCE(EXCLUDED.output, spans.output),
    output_truncated = CASE WHEN EXCLUDED.output IS NULL THEN spans.output_truncated ELSE EXCLUDED.output_truncated END,
    output_original_size_bytes = CASE WHEN EXCLUDED.output IS NULL THEN spans.output_original_size_bytes ELSE EXCLUDED.output_original_size_bytes END,
    output_truncation_reason = CASE WHEN EXCLUDED.output IS NULL THEN spans.output_truncation_reason ELSE EXCLUDED.output_truncation_reason END,
    model = COALESCE(EXCLUDED.model, spans.model),
    provider = COALESCE(EXCLUDED.provider, spans.provider),
    prompt_tokens = COALESCE(EXCLUDED.prompt_tokens, spans.prompt_tokens),
    completion_tokens = COALESCE(EXCLUDED.completion_tokens, spans.completion_tokens),
    total_tokens = COALESCE(EXCLUDED.total_tokens, spans.total_tokens),
    total_cost = COALESCE(EXCLUDED.total_cost, spans.total_cost),
    metadata = CASE
        WHEN EXCLUDED.metadata IS NOT NULL THEN spans.metadata || EXCLUDED.metadata
        ELSE spans.metadata
    END,
    sequence = COALESCE(EXCLUDED.sequence, spans.sequence),
    depth = COALESCE(EXCLUDED.depth, spans.depth),
    duration_ms = CASE
        WHEN COALESCE(
            GREATEST(spans.end_time, $11),
            spans.end_time,
            $11
        ) IS NOT NULL
        AND COALESCE(
            LEAST(
                CASE
                    WHEN spans.start_time <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                    ELSE spans.start_time
                END,
                CASE
                    WHEN $10::timestamptz <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                    ELSE $10::timestamptz
                END
            ),
            CASE
                WHEN spans.start_time <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                ELSE spans.start_time
            END,
            CASE
                WHEN $10::timestamptz <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                ELSE $10::timestamptz
            END
        ) IS NOT NULL
        THEN EXTRACT(EPOCH FROM (
            COALESCE(
                GREATEST(spans.end_time, $11),
                spans.end_time,
                $11
            ) - COALESCE(
                LEAST(
                    CASE
                        WHEN spans.start_time <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                        ELSE spans.start_time
                    END,
                    CASE
                        WHEN $10::timestamptz <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                        ELSE $10::timestamptz
                    END
                ),
                CASE
                    WHEN spans.start_time <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                    ELSE spans.start_time
                END,
                CASE
                    WHEN $10::timestamptz <= '0001-01-01 00:00:00+00'::timestamptz THEN NULL
                    ELSE $10::timestamptz
                END
            )
        )) * 1000
        ELSE spans.duration_ms
    END,
    updated_at = clock_timestamp(),
    version = spans.version + 1
RETURNING *;

-- name: UpdateSpanStatus :one
UPDATE spans
SET status = $2, end_time = $3, status_message = $4,
    duration_ms = CASE
        WHEN $3 IS NOT NULL THEN EXTRACT(EPOCH FROM ($3 - start_time)) * 1000
        ELSE duration_ms
    END,
    updated_at = NOW(), version = version + 1
WHERE id = $1
RETURNING *;

-- name: UpdateSpanOutput :one
UPDATE spans
SET output = $2, output_truncated = $3, output_original_size_bytes = $4,
    output_truncation_reason = $5, updated_at = NOW(), version = version + 1
WHERE id = $1
RETURNING *;

-- name: UpdateSpanTokens :one
UPDATE spans
SET prompt_tokens = $2, completion_tokens = $3, total_tokens = $4,
    total_cost = $5, updated_at = NOW(), version = version + 1
WHERE id = $1
RETURNING *;

-- name: DeleteSpanEventsByTrace :exec
DELETE FROM span_events
WHERE trace_id = $1;

-- name: DeleteNonRootSpansByTrace :exec
DELETE FROM spans
WHERE trace_id = $1
  AND parent_span_id IS NOT NULL;
