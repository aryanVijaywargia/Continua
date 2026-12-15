-- name: RollupTrace :exec
-- Finish a trace's totals after a batch wrote to it. Ingest runs it inside the write
-- transaction, so the totals commit with the spans. It reads the trace row only: the
-- span triggers of the baseline already added each span write to total_spans, the
-- token totals, span_cost_sum and failed_spans, so the cost of a batch does not grow
-- with the number of spans in the trace (#522).
UPDATE traces
SET
    -- Rounded to the 6 decimals of Postgres NUMERIC(12,6), without the drift of a REAL
    -- sum (0.1 + 0.2 is 0.30000000000000004). The rounding is of the sum, so 500 spans
    -- of 0.0000004 still give 0.0002 (#373).
    total_cost = round(span_cost_sum, 6),
    -- A failed trace counts at least one error even when no span failed, as the engine
    -- projection does for a failed run.
    error_count = CASE
        WHEN failed_spans = 0 AND status IN ('failed', 'error', 'cancelled') THEN 1
        ELSE failed_spans
    END,
    -- Milliseconds rounded half up, as Postgres rounds a numeric to a bigint. Integer
    -- arithmetic keeps every digit; a REAL quotient does not past 2^53 microseconds. A
    -- trace that ends before it starts has no duration: records of other batches can
    -- set the two times so (#382).
    duration_ms = CASE
        WHEN end_time IS NULL OR start_time IS NULL THEN duration_ms
        WHEN end_time >= start_time THEN (end_time - start_time + 500) / 1000
    END
WHERE id = sqlc.arg(trace_id);

-- name: RecomputeTraceSpanTotals :exec
-- Recompute the span totals that the span triggers keep from every span of the trace:
-- the repair for totals that a write outside the triggers left wrong. Run RollupTrace
-- after it. sqlc's SQLite grammar has no UPDATE ... FROM, so one row-value subquery
-- computes the totals. The token totals stop at the INTEGER maximum, as in the span
-- triggers (0003). SUM fails on an integer overflow, so they are a TOTAL, a REAL: exact
-- up to 2^53 tokens.
UPDATE traces
SET (total_spans, total_tokens_in, total_tokens_out, span_cost_sum, failed_spans) = (
    SELECT
        COUNT(*),
        CAST(min(TOTAL(spans.prompt_tokens), 9223372036854775807) AS INTEGER),
        CAST(min(TOTAL(spans.completion_tokens), 9223372036854775807) AS INTEGER),
        COALESCE(SUM(spans.total_cost), 0),
        COUNT(CASE WHEN spans.status IN ('failed', 'error') THEN 1 END)
    FROM spans
    WHERE spans.trace_id = traces.id
)
WHERE traces.id = sqlc.arg(trace_id);

-- name: ListTraceIDsAfter :many
-- A page of trace ids in id order, after the id given: RepairTraceTotals walks every
-- trace with it.
SELECT id FROM traces
WHERE id > sqlc.arg(after)
ORDER BY id
LIMIT sqlc.arg(page_size);
