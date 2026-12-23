-- name: CreateRun :one
INSERT INTO engine_runs (
    id, project_id, origin, name, run_key, status, mode, source_run_id, replay_through_seq,
    replay_released, overrides, capture_group, launch, process_pid, process_start_time,
    policy_version, tool_catalog_ref, trace_id, session_id, output_ref, error, last_call_at,
    created_at, updated_at, ended_at, mcp_ignore_args
) VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(origin), sqlc.arg(name), sqlc.narg(run_key),
    sqlc.arg(status), sqlc.arg(mode), sqlc.narg(source_run_id), sqlc.narg(replay_through_seq),
    sqlc.arg(replay_released), sqlc.narg(overrides), sqlc.narg(capture_group), sqlc.narg(launch),
    sqlc.narg(process_pid), sqlc.narg(process_start_time), sqlc.narg(policy_version),
    sqlc.narg(tool_catalog_ref), sqlc.arg(trace_id), sqlc.narg(session_id), sqlc.narg(output_ref),
    sqlc.narg(error), sqlc.narg(last_call_at), sqlc.arg(now), sqlc.arg(now), sqlc.narg(ended_at),
    sqlc.narg(mcp_ignore_args)
)
RETURNING *;

-- name: GetRunByKey :one
SELECT * FROM engine_runs
WHERE project_id = sqlc.arg(project_id) AND name = sqlc.arg(name) AND run_key = sqlc.arg(run_key);

-- name: GetRun :one
SELECT * FROM engine_runs WHERE id = ?;

-- name: GetRunByTraceID :one
-- The run of the project's trace with this external trace id.
SELECT * FROM engine_runs
WHERE trace_id = (SELECT traces.id FROM traces
                  WHERE traces.project_id = sqlc.arg(project_id) AND traces.trace_id = sqlc.arg(external_trace_id));

-- name: GetRunByTakenTrace :one
-- The run that took in the project's trace with this external trace id. No join, as in
-- GetPassExecutor.
SELECT * FROM engine_runs
WHERE id = (SELECT engine_run_traces.run_id FROM engine_run_traces
            WHERE engine_run_traces.project_id = sqlc.arg(project_id)
              AND engine_run_traces.external_trace_id = sqlc.arg(external_trace_id));

-- name: TakeTrace :exec
-- A trace that a run took in keeps the first run.
INSERT INTO engine_run_traces (project_id, external_trace_id, run_id)
VALUES (sqlc.arg(project_id), sqlc.arg(external_trace_id), sqlc.arg(run_id))
ON CONFLICT (project_id, external_trace_id) DO NOTHING;

-- name: GetRunByProcess :one
-- The run of a `continua run` process, in any project: one that goes on before one that ended,
-- then the newest.
SELECT * FROM engine_runs
WHERE process_pid = sqlc.arg(process_pid) AND process_start_time = sqlc.arg(process_start_time)
ORDER BY status IN ('completed', 'failed', 'cancelled'), id DESC
LIMIT 1;

-- name: GetProjectRun :one
SELECT * FROM engine_runs WHERE id = sqlc.arg(id) AND project_id = sqlc.arg(project_id);

-- name: ListRuns :many
-- Newest first. A NULL filter matches every run. The status is the one of ListRunStatuses.
SELECT * FROM engine_runs
WHERE engine_runs.project_id = sqlc.arg(project_id)
  AND (sqlc.narg(status) IS NULL OR CASE
          WHEN engine_runs.status <> 'open' THEN engine_runs.status
          WHEN EXISTS (SELECT 1 FROM engine_gates WHERE engine_gates.run_id = engine_runs.id
            AND engine_gates.status = 'pending' AND engine_gates.expires_at > sqlc.arg(now)) THEN 'waiting_gate'
          WHEN COALESCE(engine_runs.last_call_at, engine_runs.created_at) <= CAST(sqlc.arg(quiet_since) AS INTEGER)
            AND instr(CAST(sqlc.arg(active_runs) AS TEXT), engine_runs.id) = 0 THEN 'inactive'
          ELSE 'open' END = sqlc.narg(status))
  AND (engine_runs.origin = sqlc.narg(origin) OR sqlc.narg(origin) IS NULL)
  AND (engine_runs.name = sqlc.narg(name) OR sqlc.narg(name) IS NULL)
  AND (engine_runs.source_run_id = sqlc.narg(source_run_id) OR sqlc.narg(source_run_id) IS NULL)
  AND (engine_runs.created_at >= sqlc.narg(created_from) OR sqlc.narg(created_from) IS NULL)
  AND ((engine_runs.ended_at IS NOT NULL) = CAST(sqlc.narg(ended) AS INTEGER) OR sqlc.narg(ended) IS NULL)
ORDER BY engine_runs.created_at DESC, engine_runs.id DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListRunStatuses :many
-- The runs with the status that ListRuns selects by. No row stores the statuses waiting_gate and inactive
-- of an open run: a gate can end by its time alone, and only the server knows which agents are
-- connected. active_runs is a text with the ids of the runs that have one. The slice is last, because the
-- arguments after it would have wrong numbers.
SELECT engine_runs.id, CAST(CASE
          WHEN engine_runs.status <> 'open' THEN engine_runs.status
          WHEN EXISTS (SELECT 1 FROM engine_gates WHERE engine_gates.run_id = engine_runs.id
            AND engine_gates.status = 'pending' AND engine_gates.expires_at > sqlc.arg(now)) THEN 'waiting_gate'
          WHEN COALESCE(engine_runs.last_call_at, engine_runs.created_at) <= CAST(sqlc.arg(quiet_since) AS INTEGER)
            AND instr(CAST(sqlc.arg(active_runs) AS TEXT), engine_runs.id) = 0 THEN 'inactive'
          ELSE 'open' END AS TEXT) AS status
FROM engine_runs
WHERE engine_runs.id IN (sqlc.slice(run_ids));

-- name: ListRunsOfExecutors :many
-- The runs that the next call of one of the executors joins.
SELECT DISTINCT run_id FROM engine_executors
WHERE run_id IS NOT NULL AND executor_id IN (sqlc.slice(executor_ids));

-- name: ListRunsWithARunningStep :many
SELECT DISTINCT run_id FROM engine_steps WHERE status = 'running';

-- name: ListOpenProcessRuns :many
-- The open runs of a `continua run` process.
SELECT id, process_pid, process_start_time FROM engine_runs
WHERE process_pid IS NOT NULL AND status = 'open';

-- name: CountRuns :one
SELECT count(*) FROM engine_runs
WHERE engine_runs.project_id = sqlc.arg(project_id)
  AND (sqlc.narg(status) IS NULL OR CASE
          WHEN engine_runs.status <> 'open' THEN engine_runs.status
          WHEN EXISTS (SELECT 1 FROM engine_gates WHERE engine_gates.run_id = engine_runs.id
            AND engine_gates.status = 'pending' AND engine_gates.expires_at > sqlc.arg(now)) THEN 'waiting_gate'
          WHEN COALESCE(engine_runs.last_call_at, engine_runs.created_at) <= CAST(sqlc.arg(quiet_since) AS INTEGER)
            AND instr(CAST(sqlc.arg(active_runs) AS TEXT), engine_runs.id) = 0 THEN 'inactive'
          ELSE 'open' END = sqlc.narg(status))
  AND (engine_runs.origin = sqlc.narg(origin) OR sqlc.narg(origin) IS NULL)
  AND (engine_runs.name = sqlc.narg(name) OR sqlc.narg(name) IS NULL)
  AND (engine_runs.source_run_id = sqlc.narg(source_run_id) OR sqlc.narg(source_run_id) IS NULL)
  AND (engine_runs.created_at >= sqlc.narg(created_from) OR sqlc.narg(created_from) IS NULL)
  AND ((engine_runs.ended_at IS NOT NULL) = CAST(sqlc.narg(ended) AS INTEGER) OR sqlc.narg(ended) IS NULL);

-- name: UpdateRun :one
-- Writes the columns that change after a run is created.
UPDATE engine_runs
SET status = sqlc.arg(status),
    replay_released = sqlc.arg(replay_released),
    overrides = sqlc.narg(overrides),
    capture_group = sqlc.narg(capture_group),
    launch = sqlc.narg(launch),
    process_pid = sqlc.narg(process_pid),
    process_start_time = sqlc.narg(process_start_time),
    policy_version = sqlc.narg(policy_version),
    tool_catalog_ref = sqlc.narg(tool_catalog_ref),
    session_id = sqlc.narg(session_id),
    output_ref = sqlc.narg(output_ref),
    error = sqlc.narg(error),
    last_call_at = sqlc.narg(last_call_at),
    ended_at = sqlc.narg(ended_at),
    mcp_ignore_args = sqlc.narg(mcp_ignore_args),
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetRunLastCall :exec
UPDATE engine_runs
SET last_call_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);

-- name: StartRunTrace :exec
-- Gives the trace to the run: from now on ingest does not change its status
-- (../sqlite/traces.sql, UpsertTrace).
UPDATE traces
SET engine_run_id = sqlc.arg(run_id),
    status = 'running',
    updated_at = max(updated_at, CAST(sqlc.arg(now) AS INTEGER)),
    version = version + 1
WHERE id = sqlc.arg(trace_id);

-- name: EndRunTrace :exec
UPDATE traces
SET status = sqlc.arg(status),
    end_time = max(COALESCE(end_time, CAST(sqlc.arg(ended_at) AS INTEGER)), CAST(sqlc.arg(ended_at) AS INTEGER)),
    updated_at = max(updated_at, CAST(sqlc.arg(now) AS INTEGER)),
    version = version + 1
WHERE id = sqlc.arg(trace_id);

-- name: ListOtherKeyingsOfPass :many
-- How the other runs in which the pass began a call of this tool or name leave arguments out of its
-- key. No join, as in GetPassExecutor.
SELECT DISTINCT (SELECT engine_runs.policy_version FROM engine_runs WHERE engine_runs.id = engine_pass_calls.run_id) AS policy_version,
    (SELECT engine_runs.mcp_ignore_args FROM engine_runs WHERE engine_runs.id = engine_pass_calls.run_id) AS mcp_ignore_args
FROM engine_pass_calls
WHERE engine_pass_calls.pass_id = sqlc.arg(pass_id) AND engine_pass_calls.called = sqlc.arg(called)
  AND engine_pass_calls.began = 1 AND engine_pass_calls.run_id <> sqlc.arg(run_id);

-- name: ListArmedReplaysOfServer :many
-- The armed runs of the project that replay a call of the server, the oldest first (#592): their
-- replay set has a call of the server. A compensation is no call of the agent. A run whose source run was deleted does not know its set,
-- and a run that went live (replay_released) replays nothing.
SELECT * FROM engine_runs
WHERE engine_runs.project_id = sqlc.arg(project_id) AND engine_runs.status = 'armed'
  AND engine_runs.mode = 'replay' AND engine_runs.replay_released = 0
  AND EXISTS (SELECT 1 FROM engine_steps AS call
    WHERE call.run_id = engine_runs.source_run_id AND call.server = sqlc.arg(server) AND call.kind <> 'undo'
      AND (engine_runs.replay_through_seq IS NULL OR call.seq <= engine_runs.replay_through_seq))
ORDER BY engine_runs.id;

-- name: GetArmedRunOfGroup :one
-- The oldest armed run of the project that waits for the next run of the capture group.
SELECT * FROM engine_runs
WHERE project_id = sqlc.arg(project_id) AND status = 'armed' AND capture_group = sqlc.arg(capture_group)
ORDER BY id
LIMIT 1;
