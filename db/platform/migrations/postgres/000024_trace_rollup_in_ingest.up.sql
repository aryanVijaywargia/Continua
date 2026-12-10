-- Ingest now computes trace totals in its own transaction (#441), so a sum that
-- overflowed would fail the ingest. One span's cost fits NUMERIC(12,6); the sum of a
-- trace's spans need not. Widening the precision rewrites no rows.
ALTER TABLE traces ALTER COLUMN total_cost TYPE NUMERIC;

-- Rollup jobs River had not run yet have no worker any more. Recompute the totals of
-- every ingested trace whose stored totals disagree with its spans: that covers the
-- queued jobs and the traces a coalesced job left stale (#309). Engine run traces keep
-- the totals the engine projector writes. A trace whose token sum does not fit a
-- bigint (#503) keeps its stored totals.
UPDATE traces
SET
    total_spans = totals.total_spans,
    total_tokens_in = totals.total_tokens_in,
    total_tokens_out = totals.total_tokens_out,
    total_cost = totals.total_cost,
    error_count = totals.error_count,
    duration_ms = totals.duration_ms
FROM (
    SELECT
        t.id,
        COUNT(s.id) AS total_spans,
        COALESCE(SUM(s.prompt_tokens), 0) AS total_tokens_in,
        COALESCE(SUM(s.completion_tokens), 0) AS total_tokens_out,
        COALESCE(SUM(s.total_cost), 0) AS total_cost,
        CASE
            WHEN COUNT(s.id) FILTER (WHERE s.status IN ('failed', 'error')) = 0
                AND t.status IN ('failed', 'error', 'cancelled') THEN 1
            ELSE COUNT(s.id) FILTER (WHERE s.status IN ('failed', 'error'))
        END AS error_count,
        CASE
            WHEN t.end_time IS NOT NULL AND t.start_time IS NOT NULL
            THEN (EXTRACT(EPOCH FROM (t.end_time - t.start_time)) * 1000)::bigint
            ELSE t.duration_ms
        END AS duration_ms
    FROM traces t
    LEFT JOIN spans s ON s.trace_id = t.id
    WHERE t.engine_run_id IS NULL
    GROUP BY t.id
) AS totals
WHERE traces.id = totals.id
    AND totals.total_tokens_in <= 9223372036854775807
    AND totals.total_tokens_out <= 9223372036854775807
    AND (
        traces.total_spans IS DISTINCT FROM totals.total_spans
        OR traces.total_tokens_in IS DISTINCT FROM totals.total_tokens_in
        OR traces.total_tokens_out IS DISTINCT FROM totals.total_tokens_out
        OR traces.total_cost IS DISTINCT FROM totals.total_cost
        OR traces.error_count IS DISTINCT FROM totals.error_count
        OR traces.duration_ms IS DISTINCT FROM totals.duration_ms
    );

DELETE FROM river_job WHERE kind = 'trace_rollup';
