-- name: GetTrace :one
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.id = sqlc.arg(id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR t.project_id = sqlc.narg(project_filter_id)::uuid);

-- name: GetTraceVersion :one
-- Get trace version for optimistic concurrency checks (e.g., rollup re-enqueue).
SELECT version FROM traces WHERE id = $1;

-- name: GetTraceByExternalID :one
SELECT * FROM traces WHERE project_id = $1 AND trace_id = $2;

-- name: GetTraceByProjectAndEngineRunIDForUpdate :one
SELECT *
FROM traces
WHERE project_id = $1
  AND engine_run_id = $2
FOR UPDATE;

-- name: ListTraceSessionExternalIDs :many
-- The session each of the given traces is filed under, read without a lock. Ingest reads
-- it before its session upserts, so a session that a trace will not take is not created.
SELECT t.trace_id, s.external_id AS session_external_id
FROM traces t
JOIN sessions s ON s.id = t.session_id
WHERE t.project_id = sqlc.arg(project_id)
  AND t.trace_id = ANY(sqlc.arg(trace_ids)::text[]);

-- name: GetTraceUUID :one
SELECT id FROM traces WHERE project_id = $1 AND trace_id = $2;

-- name: LockTraceUUID :one
-- Resolve a trace by external ID and take the same row lock an UPDATE takes, so ingest
-- can lock every trace it writes under in one deterministic order before writing.
SELECT id FROM traces WHERE project_id = $1 AND trace_id = $2 FOR NO KEY UPDATE;

-- name: LockEngineRunTraces :exec
-- Lock the projected traces of several engine runs in ingest's lock order: the lock
-- LockTraceUUID takes, by project, then external trace id in byte order (ingest sorts the
-- ids in Go, hence COLLATE "C"). A subtree write and an ingest batch over the same traces
-- then queue instead of deadlocking.
SELECT id FROM traces
WHERE project_id = sqlc.arg(project_id)
  AND engine_run_id = ANY(sqlc.arg(engine_run_ids)::uuid[])
ORDER BY project_id, trace_id COLLATE "C"
FOR NO KEY UPDATE;

-- name: ListTraces :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE (sqlc.narg(project_filter_id)::uuid IS NULL OR t.project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(t.start_time, t.server_received_at) DESC, t.id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: ListTracesAsc :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE (sqlc.narg(project_filter_id)::uuid IS NULL OR t.project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(t.start_time, t.server_received_at) ASC, t.id ASC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: ListTracesBySession :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.session_id = sqlc.arg(session_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR t.project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(t.start_time, t.server_received_at) DESC, t.id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: ListTracesBySessionAsc :many
SELECT sqlc.embed(t), s.external_id AS session_external_id
FROM traces t
LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id
WHERE t.session_id = sqlc.arg(session_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR t.project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY COALESCE(t.start_time, t.server_received_at) ASC, t.id ASC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountTraces :one
SELECT COUNT(*) FROM traces
WHERE (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid);

-- name: CountTracesBySession :one
SELECT COUNT(*) FROM traces
WHERE session_id = sqlc.arg(session_id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid);

-- name: CreateTrace :one
INSERT INTO traces (
    project_id, session_id, trace_id, name, user_id, tags,
    environment, release, metadata, input, output,
    status, start_time, end_time
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING *;

-- name: CreateEngineTraceShell :one
INSERT INTO traces (
    project_id, session_id, trace_id, name, user_id, tags,
    environment, release, metadata, input, output,
    status, start_time, end_time,
    engine_run_id, engine_instance_key, engine_run_status,
    engine_custom_status, engine_wait_state, engine_pending_activity_tasks,
    engine_pending_inbox_items, engine_definition_name, engine_definition_version,
    engine_parent_run_id, engine_root_run_id, engine_child_key, engine_child_depth,
    engine_projection_state, engine_latest_history_id,
    engine_last_projected_history_id, engine_projection_updated_at
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14,
    $15, $16, $17,
    $18, $19, $20,
    $21, $22, $23,
    $24, $25, $26, $27,
    $28, $29,
    $30, $31
)
RETURNING *;

-- name: UpdateEngineTraceSummary :one
UPDATE traces
SET engine_run_status = $2,
    engine_custom_status = $3,
    engine_wait_state = $4,
    engine_pending_activity_tasks = $5,
    engine_pending_inbox_items = $6,
    updated_at = NOW(),
    version = COALESCE(version, 1) + 1
WHERE engine_run_id = $1
RETURNING *;

-- name: FlipProjectionStateToSummaryOnly :execrows
UPDATE traces
SET engine_projection_state = 'summary_only',
    engine_projection_updated_at = NOW(),
    updated_at = NOW(),
    version = COALESCE(version, 1) + 1
WHERE engine_run_id = $1
  AND COALESCE(engine_projection_state, 'up_to_date') IN ('up_to_date', 'catching_up');

-- name: FlipProjectionStateToJournalExpired :execrows
UPDATE traces
SET engine_projection_state = 'journal_expired',
    engine_projection_updated_at = NOW(),
    updated_at = NOW(),
    version = COALESCE(version, 1) + 1
WHERE engine_run_id = $1
  AND COALESCE(engine_projection_state, 'up_to_date') IN ('up_to_date', 'catching_up', 'summary_only');

-- name: FlipProjectionStateToCatchingUp :execrows
UPDATE traces
SET engine_projection_state = 'catching_up',
    engine_projection_updated_at = NOW(),
    updated_at = NOW(),
    version = COALESCE(version, 1) + 1
WHERE engine_run_id = $1
  AND COALESCE(engine_projection_state, 'up_to_date') = 'summary_only';

-- name: UpsertTrace :one
-- Upsert trace with patch semantics: NULL values don't overwrite existing.
-- 'running', which is also the ingest default for an absent status, never replaces a
-- stored status, and 'failed'/'error' is never downgraded.
INSERT INTO traces (
    project_id, session_id, trace_id, name, user_id, tags,
    environment, release, metadata, input, output,
    status, start_time, end_time, name_source
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (project_id, trace_id) DO UPDATE SET
    -- A trace keeps the first session it is filed under; a later session only files a
    -- trace that has none yet. Moving the trace used to leave the first session listing
    -- nothing.
    session_id = COALESCE(traces.session_id, EXCLUDED.session_id),
    -- A name fills a trace with no name. Otherwise a producer-set name (source 0) always
    -- replaces the stored one, and a derived name replaces only a weaker derived one: a
    -- root span name replaces a fallback, but not a workflow name an earlier export set.
    -- The two CASEs share one condition, so name and name_source change together.
    name = CASE
        WHEN EXCLUDED.name IS NOT NULL AND (
            traces.name IS NULL
            OR EXCLUDED.name_source = 0
            OR EXCLUDED.name_source < traces.name_source
        ) THEN EXCLUDED.name
        ELSE traces.name
    END,
    name_source = CASE
        WHEN EXCLUDED.name IS NOT NULL AND (
            traces.name IS NULL
            OR EXCLUDED.name_source = 0
            OR EXCLUDED.name_source < traces.name_source
        ) THEN EXCLUDED.name_source
        ELSE traces.name_source
    END,
    user_id = COALESCE(EXCLUDED.user_id, traces.user_id),
    tags = CASE WHEN EXCLUDED.tags IS NOT NULL AND array_length(EXCLUDED.tags, 1) > 0 THEN EXCLUDED.tags ELSE traces.tags END,
    environment = COALESCE(EXCLUDED.environment, traces.environment),
    release = COALESCE(EXCLUDED.release, traces.release),
    metadata = CASE
        WHEN EXCLUDED.metadata IS NOT NULL THEN traces.metadata || EXCLUDED.metadata
        ELSE traces.metadata
    END,
    input = COALESCE(EXCLUDED.input, traces.input),
    output = COALESCE(EXCLUDED.output, traces.output),
    -- A settled trace is never reopened: not by a status-less upsert (every OTLP export,
    -- since OTLP has no trace-completion concept) and not by a start record that lands
    -- after the end record (the Python SDK sends them in separate, concurrent batches).
    status = CASE
        WHEN traces.status IN ('failed', 'error') THEN traces.status
        WHEN EXCLUDED.status = 'running' THEN traces.status
        ELSE EXCLUDED.status
    END,
    start_time = COALESCE(
        LEAST(traces.start_time, EXCLUDED.start_time),
        traces.start_time,
        EXCLUDED.start_time
    ),
    end_time = COALESCE(
        GREATEST(traces.end_time, EXCLUDED.end_time),
        traces.end_time,
        EXCLUDED.end_time
    ),
    updated_at = NOW(),
    version = traces.version + 1
RETURNING *;

-- name: UpdateTraceStatus :one
UPDATE traces
SET status = $2, end_time = $3, updated_at = NOW(), version = version + 1
WHERE id = $1
RETURNING *;

-- name: UpdateTraceRollups :exec
UPDATE traces
SET
    total_spans = $2,
    total_tokens_in = $3,
    total_tokens_out = $4,
    total_cost = $5,
    error_count = $6,
    duration_ms = CASE
        WHEN end_time IS NOT NULL AND start_time IS NOT NULL
        THEN EXTRACT(EPOCH FROM (end_time - start_time)) * 1000
        ELSE duration_ms
    END,
    updated_at = NOW()
WHERE id = $1;
