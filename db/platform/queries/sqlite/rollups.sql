-- name: RollupTrace :exec
-- Recompute a trace's totals from its spans. Ingest runs it inside the write
-- transaction, so the totals commit with the spans. sqlc's SQLite grammar has no
-- UPDATE ... FROM, so one row-value subquery computes the totals.
UPDATE traces
SET (total_spans, total_tokens_in, total_tokens_out, total_cost, error_count) = (
        SELECT
            COUNT(*),
            COALESCE(SUM(spans.prompt_tokens), 0),
            COALESCE(SUM(spans.completion_tokens), 0),
            -- Rounded to the 6 decimals of Postgres NUMERIC(12,6), without the drift
            -- of a REAL sum (0.1 + 0.2 is 0.30000000000000004). The rounding is of the
            -- sum, so 500 spans of 0.0000004 still give 0.0002 (#373).
            round(COALESCE(SUM(spans.total_cost), 0), 6),
            -- A failed trace counts at least one error even when no span failed, as the
            -- engine projection does for a failed run.
            CASE
                WHEN COUNT(CASE WHEN spans.status IN ('failed', 'error') THEN 1 END) = 0
                    AND traces.status IN ('failed', 'error', 'cancelled') THEN 1
                ELSE COUNT(CASE WHEN spans.status IN ('failed', 'error') THEN 1 END)
            END
        FROM spans
        WHERE spans.trace_id = traces.id
    ),
    -- Postgres assigns the numeric milliseconds to a bigint, which rounds half away from
    -- zero; round() does the same.
    duration_ms = CASE
        WHEN traces.end_time IS NOT NULL AND traces.start_time IS NOT NULL
        THEN CAST(round((traces.end_time - traces.start_time) / 1000.0) AS INTEGER)
        ELSE traces.duration_ms
    END
WHERE traces.id = sqlc.arg(trace_id);
