-- name: OpenStepSpan :exec
-- Opens the span of a step in the platform's spans table, also again when a read runs
-- again. engine_owned keeps it from ingest (../sqlite/spans.sql, UpsertSpan). The parent
-- is the caller's own span, which the run's trace has only when the caller works in that
-- trace. Without a parent_trace_id it is a span of the run's trace.
INSERT INTO spans (
    id, project_id, trace_id, span_id, parent_span_id, name, type, status, status_message,
    level, start_time, input, input_truncated, input_original_size_bytes,
    input_truncation_reason, metadata, sequence, engine_owned, server_received_at,
    created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(trace_id), sqlc.arg(span_id),
    (SELECT CAST(sqlc.narg(parent_span_id) AS TEXT) FROM traces
     WHERE traces.id = sqlc.arg(trace_id)
       AND traces.trace_id = coalesce(CAST(sqlc.narg(parent_trace_id) AS TEXT), traces.trace_id)),
    sqlc.arg(name), sqlc.arg(type), sqlc.arg(status), sqlc.narg(status_message),
    'default', sqlc.arg(start_time), sqlc.narg(input), sqlc.arg(input_truncated),
    sqlc.narg(input_original_size_bytes), sqlc.narg(input_truncation_reason),
    sqlc.arg(metadata), sqlc.arg(sequence), 1, sqlc.arg(now), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (trace_id, span_id) DO UPDATE
SET parent_span_id = coalesce(excluded.parent_span_id, spans.parent_span_id),
    start_time = excluded.start_time,
    input = excluded.input,
    input_truncated = excluded.input_truncated,
    input_original_size_bytes = excluded.input_original_size_bytes,
    input_truncation_reason = excluded.input_truncation_reason,
    metadata = excluded.metadata,
    updated_at = max(spans.updated_at, excluded.updated_at),
    version = spans.version + 1;

-- name: UpdateStepSpan :execrows
-- Writes the columns that change after the span opens. A duration is in milliseconds,
-- rounded half up, as ingest rounds it.
UPDATE spans
SET status = sqlc.arg(status),
    status_message = sqlc.narg(status_message),
    start_time = sqlc.arg(start_time),
    end_time = sqlc.narg(end_time),
    duration_ms = (CAST(sqlc.narg(end_time) AS INTEGER) - sqlc.arg(start_time) + 500) / 1000,
    output = sqlc.narg(output),
    output_truncated = sqlc.arg(output_truncated),
    output_original_size_bytes = sqlc.narg(output_original_size_bytes),
    output_truncation_reason = sqlc.narg(output_truncation_reason),
    updated_at = max(updated_at, CAST(sqlc.arg(now) AS INTEGER)),
    version = version + 1
WHERE trace_id = sqlc.arg(trace_id) AND span_id = sqlc.arg(span_id);

-- name: PutGateSpan :exec
-- Writes the span of a gate as the gate is now (journal/gate_spans.go): it opens with the gate, and
-- the decision or the end of its time closes it. The span keeps the start that it opened with. Its
-- parent is the span of the gate's step, which can open later in the same transaction.
INSERT INTO spans (
    id, project_id, trace_id, span_id, parent_span_id, name, type, status, status_message,
    level, start_time, end_time, duration_ms, input, output, output_truncated,
    output_original_size_bytes, output_truncation_reason, metadata, engine_owned,
    server_received_at, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(trace_id), sqlc.arg(span_id),
    sqlc.arg(parent_span_id), sqlc.arg(name), 'default', sqlc.arg(status),
    sqlc.narg(status_message), 'default', sqlc.arg(start_time), sqlc.narg(end_time),
    (CAST(sqlc.narg(end_time) AS INTEGER) - sqlc.arg(start_time) + 500) / 1000,
    sqlc.arg(input), sqlc.narg(output), sqlc.arg(output_truncated),
    sqlc.narg(output_original_size_bytes), sqlc.narg(output_truncation_reason),
    sqlc.arg(metadata), 1, sqlc.arg(now), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (trace_id, span_id) DO UPDATE
SET status = excluded.status,
    status_message = excluded.status_message,
    end_time = excluded.end_time,
    duration_ms = (excluded.end_time - spans.start_time + 500) / 1000,
    output = excluded.output,
    output_truncated = excluded.output_truncated,
    output_original_size_bytes = excluded.output_original_size_bytes,
    output_truncation_reason = excluded.output_truncation_reason,
    updated_at = max(spans.updated_at, excluded.updated_at),
    version = spans.version + 1;
