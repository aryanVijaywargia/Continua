-- A trace's token totals stop at the INTEGER maximum, 9223372036854775807. Ingest caps
-- one span's count at 1e12, but a trace has no span limit. Past the maximum, SQLite
-- turned the sum into a REAL, which the STRICT traces table refused, so every later
-- write of a span of the trace failed (#382). An integer sum that overflows is a REAL
-- larger than the maximum, and min() then gives the maximum. Once a total stops there,
-- a later change of a span is added to the maximum, not to the true sum. Postgres caps
-- its rollup sum in db/platform/queries/rollups.sql. The triggers are those of
-- 0001_init.sql with the cap; that file explains them.
DROP TRIGGER spans_update_trace_insert;
DROP TRIGGER spans_update_trace_update;

CREATE TRIGGER spans_update_trace_insert AFTER INSERT ON spans
BEGIN
    UPDATE traces
    SET version = version + 1,
        updated_at = max(updated_at, NEW.updated_at),
        total_spans = COALESCE(total_spans, 0) + 1,
        total_tokens_in = min(total_tokens_in + COALESCE(NEW.prompt_tokens, 0), 9223372036854775807),
        total_tokens_out = min(total_tokens_out + COALESCE(NEW.completion_tokens, 0), 9223372036854775807),
        span_cost_sum = span_cost_sum + COALESCE(NEW.total_cost, 0),
        failed_spans = failed_spans + (NEW.status IN ('failed', 'error'))
    WHERE id = NEW.trace_id;
END;

CREATE TRIGGER spans_update_trace_update AFTER UPDATE ON spans
BEGIN
    UPDATE traces
    SET version = version + 1,
        updated_at = max(updated_at, NEW.updated_at),
        total_tokens_in = min(
            total_tokens_in + (COALESCE(NEW.prompt_tokens, 0) - COALESCE(OLD.prompt_tokens, 0)),
            9223372036854775807
        ),
        total_tokens_out = min(
            total_tokens_out + (COALESCE(NEW.completion_tokens, 0) - COALESCE(OLD.completion_tokens, 0)),
            9223372036854775807
        ),
        span_cost_sum = span_cost_sum
            + (COALESCE(NEW.total_cost, 0) - COALESCE(OLD.total_cost, 0)),
        failed_spans = failed_spans
            + ((NEW.status IN ('failed', 'error')) - (OLD.status IN ('failed', 'error')))
    WHERE id = NEW.trace_id;
END;
