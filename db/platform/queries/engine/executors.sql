-- name: RegisterExecutor :one
-- Registering an executor again updates it and keeps its first registered_at. Without a
-- run_id it also keeps the run that it is bound to, and without a pass_id its pass.
INSERT INTO engine_executors (
    executor_id, kind, server, upstream_argv, upstream_url, upstream_sha256, cwd, pid_chain,
    client_info, capture_group, run_id, run_binding, pass_id, registered_at, updated_at
) VALUES (
    sqlc.arg(executor_id), sqlc.arg(kind), sqlc.narg(server), sqlc.narg(upstream_argv),
    sqlc.narg(upstream_url), sqlc.narg(upstream_sha256), sqlc.arg(cwd), sqlc.arg(pid_chain),
    sqlc.narg(client_info), sqlc.narg(capture_group), sqlc.narg(run_id), sqlc.narg(run_binding),
    sqlc.narg(pass_id), sqlc.arg(registered_at), sqlc.arg(now)
)
ON CONFLICT (executor_id) DO UPDATE
SET kind = excluded.kind,
    server = excluded.server,
    upstream_argv = excluded.upstream_argv,
    upstream_url = excluded.upstream_url,
    upstream_sha256 = excluded.upstream_sha256,
    cwd = excluded.cwd,
    pid_chain = excluded.pid_chain,
    client_info = excluded.client_info,
    capture_group = excluded.capture_group,
    run_id = coalesce(excluded.run_id, engine_executors.run_id),
    run_binding = coalesce(excluded.run_binding, engine_executors.run_binding),
    pass_id = coalesce(excluded.pass_id, engine_executors.pass_id),
    updated_at = excluded.updated_at
RETURNING *;

-- name: GetExecutor :one
SELECT * FROM engine_executors WHERE executor_id = ?;

-- name: GetRunHolder :one
-- The SDK executor of the run that registered last. No two have the same registered_at.
SELECT * FROM engine_executors
WHERE run_id = ? AND kind = 'sdk'
ORDER BY registered_at DESC
LIMIT 1;

-- name: GetPassExecutor :one
-- The newest executor of the pass with the run of a trace context or of a connection in the
-- project: the run that a new MCP session of the same agent life joins (#735). No join: with the
-- statistics of a time when the file had few runs, SQLite would read each run of the project for
-- each row (#741). A subquery on the id of the run searches its key.
SELECT * FROM engine_executors
WHERE pass_id = sqlc.arg(pass_id)
  AND (SELECT engine_runs.project_id FROM engine_runs WHERE engine_runs.id = engine_executors.run_id) = sqlc.arg(project_id)
  AND run_binding IN ('context', 'connection')
ORDER BY updated_at DESC
LIMIT 1;

-- name: ListExecutors :many
SELECT * FROM engine_executors WHERE executor_id IN (sqlc.slice(executor_ids));

-- name: ListRunExecutors :many
-- The executors that the run is bound to, or that ran a step of it.
SELECT * FROM engine_executors
WHERE engine_executors.run_id = sqlc.arg(run_id)
   OR engine_executors.executor_id IN (
       SELECT engine_steps.executor_id FROM engine_steps WHERE engine_steps.run_id = sqlc.arg(run_id)
       UNION
       SELECT engine_steps.ran_executor_id FROM engine_steps WHERE engine_steps.run_id = sqlc.arg(run_id))
ORDER BY engine_executors.registered_at;

-- name: ListPlainUpstreams :many
-- The executors whose upstream hash is not sealed: an older continua stored it as it came.
SELECT executor_id, upstream_sha256 FROM engine_executors
WHERE upstream_sha256 IS NOT NULL AND upstream_sha256 NOT LIKE 'hmac:%';

-- name: SetUpstreamHash :exec
UPDATE engine_executors SET upstream_sha256 = sqlc.arg(upstream_sha256) WHERE executor_id = sqlc.arg(executor_id);
