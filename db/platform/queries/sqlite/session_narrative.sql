-- name: GetSessionNarrativeSummary :one
-- A session with no trace gets one row of zeros. Its started_at and last_activity_at
-- are -62135596800000000, which is 0001-01-01 in microseconds (Go's zero time), as
-- Postgres returns '0001-01-01'. The multi-argument max returns NULL for the NULL row
-- of the LEFT JOIN, and the aggregate MAX skips it, as GREATEST does on Postgres.
SELECT
    s.id AS session_id,
    COUNT(t.id) AS total_trace_count,
    COUNT(t.id) FILTER (
        WHERE COALESCE(lower(t.status), '') NOT IN ('completed', 'ok', 'failed', 'error', 'cancelled')
    ) AS running_trace_count,
    COUNT(t.id) FILTER (
        WHERE COALESCE(lower(t.status), '') IN ('completed', 'ok')
    ) AS completed_trace_count,
    COUNT(t.id) FILTER (
        WHERE COALESCE(lower(t.status), '') IN ('failed', 'error', 'cancelled')
    ) AS failed_trace_count,
    -- The token sums stop at the INTEGER maximum, as a trace's totals do (schema 0003).
    -- SUM fails on an integer overflow, so they are a TOTAL, a REAL: exact up to 2^53.
    CAST(min(TOTAL(t.total_tokens_in), 9223372036854775807) AS INTEGER) AS total_tokens_in,
    CAST(min(TOTAL(t.total_tokens_out), 9223372036854775807) AS INTEGER) AS total_tokens_out,
    -- Rounded to the 6 decimals of Postgres NUMERIC(12,6), without the REAL sum's drift.
    round(COALESCE(SUM(t.total_cost), 0), 6) AS total_cost_usd,
    CAST(COALESCE(
        MIN(COALESCE(t.start_time, t.server_received_at)),
        -62135596800000000
    ) AS INTEGER) AS started_at,
    CAST(COALESCE(
        MAX(max(t.server_received_at, COALESCE(t.end_time, 0))),
        -62135596800000000
    ) AS INTEGER) AS last_activity_at
FROM sessions s
LEFT JOIN traces t
    ON t.session_id = s.id
   AND t.project_id = s.project_id
WHERE s.id = sqlc.arg(id)
  AND s.project_id = sqlc.arg(project_id)
GROUP BY s.id;

-- name: ListSessionNarrativeTraces :many
-- The first traces of a session, oldest first, with the latest activity of each.
-- Postgres caps the traces in a CTE and joins the span and event activity to them. A
-- CTE column loses the uuid override in sqlc, so here correlated subqueries read the
-- activity of each returned trace. idx_traces_project_session holds the order, so
-- SQLite stops at the limit and runs the subqueries for the returned traces only. Every
-- argument of the multi-argument max is not NULL, as GREATEST would skip a NULL.
SELECT
    t.id,
    t.trace_id,
    t.name,
    t.status,
    t.user_id,
    CAST(COALESCE(t.start_time, t.server_received_at) AS INTEGER) AS started_at,
    t.end_time AS ended_at,
    t.metadata,
    t.total_tokens_in,
    t.total_tokens_out,
    t.total_cost AS total_cost_usd,
    t.error_count,
    CAST(max(
        t.server_received_at,
        COALESCE(t.end_time, 0),
        COALESCE((
            SELECT MAX(max(s.start_time, COALESCE(s.end_time, 0)))
            FROM spans s
            WHERE s.trace_id = t.id
        ), 0),
        COALESCE((
            SELECT MAX(max(COALESCE(se.event_ts, 0), se.server_ingested_at))
            FROM span_events se
            WHERE se.trace_id = t.id
        ), 0)
    ) AS INTEGER) AS latest_activity_at,
    -- Milliseconds rounded half away from zero, as Postgres rounds a numeric to a
    -- bigint, in integer arithmetic (a REAL quotient loses digits past 2^53).
    CAST(CASE
        WHEN t.end_time IS NULL THEN -1
        ELSE (t.end_time - COALESCE(t.start_time, t.server_received_at)
            + CASE WHEN t.end_time >= COALESCE(t.start_time, t.server_received_at) THEN 500 ELSE -500 END) / 1000
    END AS INTEGER) AS duration_ms
FROM traces t
WHERE t.session_id = sqlc.arg(session_id)
  AND t.project_id = sqlc.arg(project_id)
ORDER BY COALESCE(t.start_time, t.server_received_at) ASC, t.id ASC
LIMIT sqlc.arg('limit');

-- name: ListSessionNarrativeSemanticEvents :many
SELECT
    sqlc.embed(se),
    s.name AS span_name
FROM span_events se
LEFT JOIN spans s
    ON s.trace_id = se.trace_id
   AND s.span_id = se.span_id
WHERE se.trace_id IN (sqlc.slice(trace_ids))
  AND se.event_type IN ('decision', 'effect', 'wait')
ORDER BY COALESCE(se.event_ts, se.server_ingested_at) ASC, se.sequence ASC NULLS LAST;
