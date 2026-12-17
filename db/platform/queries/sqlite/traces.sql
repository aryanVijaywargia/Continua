-- name: GetTrace :one
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.id = sqlc.arg(id)
  AND t.project_id = sqlc.arg(project_id);

-- name: GetTraceByExternalID :one
SELECT * FROM traces WHERE project_id = ? AND trace_id = ?;

-- name: ListTraceSessionExternalIDs :many
-- The session each of the given traces is filed under. Ingest reads it before its
-- session upserts, so a session that a trace will not take is not created.
SELECT t.trace_id, s.external_id AS session_external_id
FROM traces t
JOIN sessions s ON s.id = t.session_id
WHERE t.project_id = sqlc.arg(project_id)
  AND t.trace_id IN (sqlc.slice(trace_ids));

-- name: LockTraceUUID :one
-- Resolve a trace by external id. Postgres takes the trace's row lock here. A SQLite
-- write transaction holds the database's write lock from BEGIN IMMEDIATE on, so the
-- read alone keeps other writers off the trace until the transaction ends.
SELECT id FROM traces WHERE project_id = ? AND trace_id = ?;

-- name: ListTraces :many
-- idx_traces_project_time serves the order of the four trace lists.
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.project_id = sqlc.arg(project_id)
ORDER BY COALESCE(t.start_time, t.server_received_at) DESC, t.id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: ListTracesAsc :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.project_id = sqlc.arg(project_id)
ORDER BY COALESCE(t.start_time, t.server_received_at) ASC, t.id ASC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: ListTracesBySession :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.session_id = sqlc.arg(session_id)
  AND t.project_id = sqlc.arg(project_id)
ORDER BY COALESCE(t.start_time, t.server_received_at) DESC, t.id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: ListTracesBySessionAsc :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.session_id = sqlc.arg(session_id)
  AND t.project_id = sqlc.arg(project_id)
ORDER BY COALESCE(t.start_time, t.server_received_at) ASC, t.id ASC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountTraces :one
SELECT COUNT(*) FROM traces WHERE project_id = ?;

-- name: CountTracesBySession :one
SELECT COUNT(*) FROM traces
WHERE session_id = sqlc.arg(session_id)
  AND project_id = sqlc.arg(project_id);

-- name: CreateEngineTraceShell :one
INSERT INTO traces (
    id, project_id, session_id, trace_id, name, user_id, tags,
    environment, release, metadata, input, output,
    status, start_time, end_time,
    engine_run_id, engine_instance_key, engine_run_status,
    engine_custom_status, engine_wait_state, engine_pending_activity_tasks,
    engine_pending_inbox_items, engine_definition_name, engine_definition_version,
    engine_parent_run_id, engine_root_run_id, engine_child_key, engine_child_depth,
    engine_projection_state, engine_latest_history_id,
    engine_last_projected_history_id, engine_projection_updated_at,
    server_received_at, created_at, updated_at
)
VALUES (
    ?, ?, ?, ?, ?, ?, ?,
    ?, ?, ?, ?, ?,
    ?, ?, ?,
    ?, ?, ?,
    ?, ?, ?,
    ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?,
    ?, ?,
    ?, ?, ?
)
RETURNING *;

-- name: UpdateEngineTraceSummary :one
-- The IS NOT NULL term matches the WHERE of the partial unique index on engine_run_id,
-- so SQLite can read the row through it.
UPDATE traces
SET engine_run_status = sqlc.narg(engine_run_status),
    engine_custom_status = sqlc.narg(engine_custom_status),
    engine_wait_state = sqlc.narg(engine_wait_state),
    engine_pending_activity_tasks = sqlc.narg(engine_pending_activity_tasks),
    engine_pending_inbox_items = sqlc.narg(engine_pending_inbox_items),
    updated_at = max(updated_at, CAST(sqlc.arg(updated_at) AS INTEGER)),
    version = COALESCE(version, 1) + 1
WHERE engine_run_id = sqlc.arg(engine_run_id)
  AND engine_run_id IS NOT NULL
RETURNING *;

-- name: UpsertTrace :one
-- Upsert trace with patch semantics: NULL values don't overwrite existing.
-- 'running', which is also the ingest default for an absent status, never replaces a
-- stored status, and 'failed'/'error' is never downgraded. ../traces.sql explains each
-- rule; this port keeps them. Where Postgres uses LEAST and GREATEST, which skip a
-- NULL, SQLite's min and max return NULL, and the COALESCE around them then takes the
-- one value that is set.
--
-- The metadata merge gives what Postgres `COALESCE(traces.metadata, '{}') ||
-- excluded.metadata` gives: a shallow merge in which the incoming keys win
-- (sessions.sql UpsertSessionContext has the method). A stored NULL metadata merges as
-- an empty object, because json_each(NULL) has no rows, so a trace that arrived without
-- metadata keeps the metadata of later records (#552).
INSERT INTO traces (
    id, project_id, session_id, trace_id, name, user_id, tags,
    environment, release, metadata, input, output,
    status, start_time, end_time, name_source,
    input_truncated, input_original_size_bytes, input_truncation_reason,
    output_truncated, output_original_size_bytes, output_truncation_reason,
    server_received_at, created_at, updated_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.narg(session_id), sqlc.arg(trace_id), sqlc.narg(name),
    sqlc.narg(user_id), sqlc.narg(tags), sqlc.narg(environment), sqlc.narg(release), sqlc.narg(metadata),
    sqlc.narg(input), sqlc.narg(output), sqlc.arg(status), sqlc.narg(start_time), sqlc.narg(end_time),
    sqlc.arg(name_source),
    sqlc.narg(input_truncated), sqlc.narg(input_original_size_bytes), sqlc.narg(input_truncation_reason),
    sqlc.narg(output_truncated), sqlc.narg(output_original_size_bytes), sqlc.narg(output_truncation_reason),
    sqlc.arg(now), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (project_id, trace_id) DO UPDATE SET
    session_id = COALESCE(traces.session_id, excluded.session_id),
    name = CASE
        WHEN excluded.name IS NOT NULL AND (
            traces.name IS NULL
            OR excluded.name_source = 0
            OR excluded.name_source < traces.name_source
        ) THEN excluded.name
        ELSE traces.name
    END,
    name_source = CASE
        WHEN excluded.name IS NOT NULL AND (
            traces.name IS NULL
            OR excluded.name_source = 0
            OR excluded.name_source < traces.name_source
        ) THEN excluded.name_source
        ELSE traces.name_source
    END,
    user_id = COALESCE(excluded.user_id, traces.user_id),
    tags = CASE
        WHEN excluded.tags IS NOT NULL AND json_array_length(excluded.tags) > 0 THEN excluded.tags
        ELSE traces.tags
    END,
    environment = COALESCE(excluded.environment, traces.environment),
    release = COALESCE(excluded.release, traces.release),
    metadata = CASE
        WHEN excluded.metadata IS NOT NULL THEN (
            SELECT json_group_object(
                merged.key,
                CASE WHEN merged.from_incoming
                    THEN excluded.metadata -> merged.path
                    ELSE traces.metadata -> merged.path
                END
            )
            FROM (
                SELECT keys.key, keys.fullkey AS path, max(keys.from_incoming) AS from_incoming
                FROM (
                    SELECT key, fullkey, 0 AS from_incoming FROM json_each(traces.metadata)
                    UNION ALL
                    SELECT key, fullkey, 1 AS from_incoming FROM json_each(excluded.metadata)
                ) AS keys
                GROUP BY keys.key
            ) AS merged
        )
        ELSE traces.metadata
    END,
    input = COALESCE(excluded.input, traces.input),
    output = COALESCE(excluded.output, traces.output),
    -- A payload's truncation state travels with the payload: a patch without one keeps
    -- the stored state, as on spans.
    input_truncated = CASE WHEN excluded.input IS NULL THEN traces.input_truncated ELSE excluded.input_truncated END,
    input_original_size_bytes = CASE WHEN excluded.input IS NULL THEN traces.input_original_size_bytes ELSE excluded.input_original_size_bytes END,
    input_truncation_reason = CASE WHEN excluded.input IS NULL THEN traces.input_truncation_reason ELSE excluded.input_truncation_reason END,
    output_truncated = CASE WHEN excluded.output IS NULL THEN traces.output_truncated ELSE excluded.output_truncated END,
    output_original_size_bytes = CASE WHEN excluded.output IS NULL THEN traces.output_original_size_bytes ELSE excluded.output_original_size_bytes END,
    output_truncation_reason = CASE WHEN excluded.output IS NULL THEN traces.output_truncation_reason ELSE excluded.output_truncation_reason END,
    -- The engine journal owns the status of a run's trace (#455). Only the journal sets
    -- engine_run_id in this store.
    status = CASE
        WHEN traces.engine_run_id IS NOT NULL THEN traces.status
        WHEN traces.status IN ('failed', 'error') THEN traces.status
        WHEN excluded.status = 'running' THEN traces.status
        ELSE excluded.status
    END,
    start_time = COALESCE(
        min(traces.start_time, excluded.start_time),
        traces.start_time,
        excluded.start_time
    ),
    end_time = COALESCE(
        max(traces.end_time, excluded.end_time),
        traces.end_time,
        excluded.end_time
    ),
    -- updated_at never moves back, as in the span triggers of the baseline.
    updated_at = max(traces.updated_at, excluded.updated_at),
    version = traces.version + 1
RETURNING *;
