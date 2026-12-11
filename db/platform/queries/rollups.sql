-- name: RollupTrace :exec
-- Recompute a trace's totals from its spans. Ingest runs it inside the write
-- transaction, after it has locked the trace, so the totals commit with the spans.
UPDATE traces
SET
    total_spans = totals.total_spans,
    total_tokens_in = totals.total_tokens_in,
    total_tokens_out = totals.total_tokens_out,
    total_cost = totals.total_cost,
    -- A failed trace counts at least one error even when no span failed, as the
    -- engine projection does for a failed run.
    error_count = CASE
        WHEN totals.error_count = 0 AND traces.status IN ('failed', 'error', 'cancelled') THEN 1
        ELSE totals.error_count
    END,
    duration_ms = CASE
        WHEN traces.end_time IS NOT NULL AND traces.start_time IS NOT NULL
        THEN EXTRACT(EPOCH FROM (traces.end_time - traces.start_time)) * 1000
        ELSE traces.duration_ms
    END
FROM (
    SELECT
        COUNT(*) AS total_spans,
        COALESCE(SUM(prompt_tokens), 0) AS total_tokens_in,
        COALESCE(SUM(completion_tokens), 0) AS total_tokens_out,
        COALESCE(SUM(total_cost), 0) AS total_cost,
        COUNT(CASE WHEN status IN ('failed', 'error') THEN 1 END) AS error_count
    FROM spans
    WHERE trace_id = sqlc.arg(trace_id)
) AS totals
WHERE traces.id = sqlc.arg(trace_id);
