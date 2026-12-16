-- name: NextStepSeq :one
SELECT CAST(coalesce(max(seq), 0) + 1 AS INTEGER) FROM engine_steps WHERE run_id = ?;

-- name: NextCompletionOrder :one
SELECT CAST(coalesce(max(completion_order), 0) + 1 AS INTEGER) FROM engine_steps WHERE run_id = ?;

-- name: InsertStep :one
INSERT INTO engine_steps (
    run_id, seq, step_key, pass_id, occurrence, kind, server, tool, step_name, args_hash,
    effect, status, input_ref, effective_input_ref, output_ref, is_error, error, attempt,
    client_call_id, jsonrpc_id, executor_id, source_run_id, source_seq, resumed, diverged,
    gate_id, compensates_seq, completion_order, undo_state, undo_spec, policy_version,
    policy_rule, span_id, started_at, ended_at
) VALUES (
    sqlc.arg(run_id), sqlc.arg(seq), sqlc.arg(step_key), sqlc.narg(pass_id), sqlc.narg(occurrence),
    sqlc.arg(kind), sqlc.narg(server), sqlc.narg(tool), sqlc.narg(step_name), sqlc.narg(args_hash),
    sqlc.arg(effect), sqlc.arg(status), sqlc.narg(input_ref), sqlc.narg(effective_input_ref),
    sqlc.narg(output_ref), sqlc.arg(is_error), sqlc.narg(error), sqlc.arg(attempt),
    sqlc.narg(client_call_id), sqlc.narg(jsonrpc_id), sqlc.narg(executor_id),
    sqlc.narg(source_run_id), sqlc.narg(source_seq), sqlc.arg(resumed), sqlc.arg(diverged),
    sqlc.narg(gate_id), sqlc.narg(compensates_seq), sqlc.narg(completion_order),
    sqlc.arg(undo_state), sqlc.narg(undo_spec), sqlc.narg(policy_version), sqlc.narg(policy_rule),
    sqlc.arg(span_id), sqlc.narg(started_at), sqlc.narg(ended_at)
)
RETURNING *;

-- name: GetStep :one
SELECT * FROM engine_steps WHERE run_id = ? AND seq = ?;

-- name: GetStepByClientCallID :one
SELECT * FROM engine_steps WHERE run_id = ? AND client_call_id = ?;

-- name: GetStepByKey :one
SELECT * FROM engine_steps WHERE run_id = ? AND step_key = ?;

-- name: ListRunSteps :many
SELECT * FROM engine_steps WHERE run_id = ? ORDER BY seq;

-- name: CountRunSteps :many
-- One row for each of the runs that has a step.
SELECT run_id, count(*) AS total,
    count(*) FILTER (WHERE status = 'failed' OR is_error = 1) AS failed,
    count(*) FILTER (WHERE status = 'in_doubt') AS in_doubt
FROM engine_steps
WHERE run_id IN (sqlc.slice(run_ids))
GROUP BY run_id;

-- name: UpdateStep :one
-- Writes the columns that change after a step begins.
UPDATE engine_steps
SET pass_id = sqlc.narg(pass_id),
    occurrence = sqlc.narg(occurrence),
    status = sqlc.arg(status),
    effective_input_ref = sqlc.narg(effective_input_ref),
    output_ref = sqlc.narg(output_ref),
    is_error = sqlc.arg(is_error),
    error = sqlc.narg(error),
    attempt = sqlc.arg(attempt),
    client_call_id = sqlc.narg(client_call_id),
    jsonrpc_id = sqlc.narg(jsonrpc_id),
    executor_id = sqlc.narg(executor_id),
    source_run_id = sqlc.narg(source_run_id),
    source_seq = sqlc.narg(source_seq),
    resumed = sqlc.arg(resumed),
    diverged = sqlc.arg(diverged),
    gate_id = sqlc.narg(gate_id),
    completion_order = sqlc.narg(completion_order),
    undo_state = sqlc.arg(undo_state),
    undo_spec = sqlc.narg(undo_spec),
    policy_version = sqlc.narg(policy_version),
    policy_rule = sqlc.narg(policy_rule),
    started_at = sqlc.narg(started_at),
    ended_at = sqlc.narg(ended_at)
WHERE run_id = sqlc.arg(run_id) AND seq = sqlc.arg(seq)
RETURNING *;

-- name: ListRunningExecutors :many
-- The executors that have a running write step.
SELECT DISTINCT CAST(executor_id AS TEXT) AS executor_id FROM engine_steps
WHERE status = 'running' AND effect = 'write' AND executor_id IS NOT NULL;

-- name: MarkStepsInDoubt :execrows
-- The running write steps of one executor, or with a NULL executor_id those that no
-- executor ran.
UPDATE engine_steps
SET status = 'in_doubt'
WHERE status = 'running' AND effect = 'write' AND executor_id IS sqlc.narg(executor_id);

-- name: CountStepsInKeyRange :one
-- The steps whose step key is in [from_key, to_key).
SELECT count(*) FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND step_key >= sqlc.arg(from_key) AND step_key < sqlc.arg(to_key);

-- name: ListStepsByOccurrence :many
SELECT * FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND occurrence = sqlc.arg(occurrence)
  AND step_key >= sqlc.arg(from_key) AND step_key < sqlc.arg(to_key)
ORDER BY seq;

-- name: ListStepsInDoubt :many
SELECT * FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND status = 'in_doubt'
  AND step_key >= sqlc.arg(from_key) AND step_key < sqlc.arg(to_key)
ORDER BY seq;

-- name: InsertTakenCall :exec
INSERT INTO engine_taken_calls (run_id, client_call_id, seq)
VALUES (sqlc.arg(run_id), sqlc.arg(client_call_id), sqlc.arg(seq));

-- name: GetTakenStep :one
-- The step that a call of an earlier pass had before a later pass took it over.
SELECT engine_steps.* FROM engine_steps
JOIN engine_taken_calls ON engine_taken_calls.run_id = engine_steps.run_id
    AND engine_taken_calls.seq = engine_steps.seq
WHERE engine_taken_calls.run_id = sqlc.arg(run_id)
  AND engine_taken_calls.client_call_id = sqlc.arg(client_call_id);
