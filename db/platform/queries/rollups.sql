-- name: ComputeTraceRollups :one
-- Compute rollup values for a trace by aggregating span data.
SELECT
    COUNT(*)::int AS total_spans,
    COALESCE(SUM(prompt_tokens), 0)::bigint AS total_tokens_in,
    COALESCE(SUM(completion_tokens), 0)::bigint AS total_tokens_out,
    COALESCE(SUM(total_cost), 0) AS total_cost,
    -- A failed trace counts at least one error even when no span failed, as the
    -- engine projection does for a failed run.
    GREATEST(
        COUNT(*) FILTER (WHERE status IN ('failed', 'error')),
        (SELECT COUNT(*) FROM traces t WHERE t.id = sqlc.arg(trace_id) AND t.status IN ('failed', 'error', 'cancelled'))
    )::int AS error_count
FROM spans
WHERE trace_id = sqlc.arg(trace_id);
