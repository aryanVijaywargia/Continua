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
    -- A trace that ends before it starts has no duration: records of other batches can
    -- set the two times so (#382).
    duration_ms = CASE
        WHEN traces.end_time IS NULL OR traces.start_time IS NULL THEN traces.duration_ms
        WHEN traces.end_time >= traces.start_time
        THEN EXTRACT(EPOCH FROM (traces.end_time - traces.start_time)) * 1000
    END
FROM (
    -- The token totals stop at the bigint maximum. Ingest caps one span's count at
    -- 1e12, but a trace has no span limit, and a sum past the maximum failed this
    -- update, and so every later batch of the trace (#382).
    SELECT
        COUNT(*) AS total_spans,
        LEAST(COALESCE(SUM(prompt_tokens), 0), 9223372036854775807) AS total_tokens_in,
        LEAST(COALESCE(SUM(completion_tokens), 0), 9223372036854775807) AS total_tokens_out,
        COALESCE(SUM(total_cost), 0) AS total_cost,
        COUNT(CASE WHEN status IN ('failed', 'error') THEN 1 END) AS error_count
    FROM spans
    WHERE trace_id = sqlc.arg(trace_id)
) AS totals
WHERE traces.id = sqlc.arg(trace_id);
