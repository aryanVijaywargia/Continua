-- name: NextStepSeq :one
SELECT CAST(coalesce(max(seq), 0) + 1 AS INTEGER) FROM engine_steps WHERE run_id = ?;

-- name: NextCompletionOrder :one
SELECT CAST(coalesce(max(completion_order), 0) + 1 AS INTEGER) FROM engine_steps WHERE run_id = ?;

-- name: InsertStep :exec
INSERT INTO engine_steps (
    run_id, seq, step_key, pass_id, occurrence, kind, server, tool, step_name, args_hash,
    effect, status, input_ref, effective_input_ref, output_ref, is_error, error, attempt,
    client_call_id, jsonrpc_id, executor_id, source_run_id, source_seq, resumed, diverged,
    gate_id, compensates_seq, completion_order, undo_state, undo_spec, policy_version,
    policy_rule, span_id, started_at, ended_at, ran_executor_id, ran_at,
    ran_before_executor_id, ran_before_at
) VALUES (
    sqlc.arg(run_id), sqlc.arg(seq), sqlc.arg(step_key), sqlc.narg(pass_id), sqlc.narg(occurrence),
    sqlc.arg(kind), sqlc.narg(server), sqlc.narg(tool), sqlc.narg(step_name), sqlc.narg(args_hash),
    sqlc.arg(effect), sqlc.arg(status), sqlc.narg(input_ref), sqlc.narg(effective_input_ref),
    sqlc.narg(output_ref), sqlc.arg(is_error), sqlc.narg(error), sqlc.arg(attempt),
    sqlc.narg(client_call_id), sqlc.narg(jsonrpc_id), sqlc.narg(executor_id),
    sqlc.narg(source_run_id), sqlc.narg(source_seq), sqlc.arg(resumed), sqlc.arg(diverged),
    sqlc.narg(gate_id), sqlc.narg(compensates_seq), sqlc.narg(completion_order),
    sqlc.arg(undo_state), sqlc.narg(undo_spec), sqlc.narg(policy_version), sqlc.narg(policy_rule),
    sqlc.arg(span_id), sqlc.narg(started_at), sqlc.narg(ended_at), sqlc.narg(ran_executor_id),
    sqlc.narg(ran_at), sqlc.narg(ran_before_executor_id), sqlc.narg(ran_before_at)
);

-- name: GetStep :one
SELECT * FROM engine_steps WHERE run_id = ? AND seq = ?;

-- name: GetStepByClientCallID :one
SELECT * FROM engine_steps WHERE run_id = ? AND client_call_id = ?;

-- name: ListStepsOfCall :many
-- The steps that the call of the executor holds, in any run.
SELECT * FROM engine_steps WHERE client_call_id = sqlc.arg(client_call_id) AND executor_id = sqlc.arg(executor_id)
ORDER BY run_id, seq;

-- name: GetStepByKey :one
SELECT * FROM engine_steps WHERE run_id = ? AND step_key = ?;

-- name: ListRunSteps :many
SELECT * FROM engine_steps WHERE run_id = ? ORDER BY seq;

-- name: ListWaitingProgramSteps :many
-- The calls of an SDK program that wait for a decision, or did not take theirs yet.
SELECT * FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND status = 'awaiting_gate' AND kind NOT IN ('undo', 'mcp')
ORDER BY seq;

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
    args_hash = sqlc.narg(args_hash),
    effect = sqlc.arg(effect),
    status = sqlc.arg(status),
    input_ref = sqlc.narg(input_ref),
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
    ended_at = sqlc.narg(ended_at),
    ran_executor_id = sqlc.narg(ran_executor_id),
    ran_at = sqlc.narg(ran_at),
    ran_before_executor_id = sqlc.narg(ran_before_executor_id),
    ran_before_at = sqlc.narg(ran_before_at)
WHERE run_id = sqlc.arg(run_id) AND seq = sqlc.arg(seq)
RETURNING *;

-- name: EndStep :execrows
-- Writes only the columns that the end of a call changes. SQLite writes each index again that has a
-- column of the SET, so UpdateStep would also write those of the call, which stay as they are.
UPDATE engine_steps
SET status = sqlc.arg(status),
    output_ref = sqlc.narg(output_ref),
    is_error = sqlc.arg(is_error),
    error = sqlc.narg(error),
    completion_order = sqlc.narg(completion_order),
    undo_state = sqlc.arg(undo_state),
    undo_spec = sqlc.narg(undo_spec),
    ended_at = sqlc.narg(ended_at)
WHERE run_id = sqlc.arg(run_id) AND seq = sqlc.arg(seq);

-- name: ListRunningExecutors :many
-- The executors that have a running step.
SELECT DISTINCT CAST(executor_id AS TEXT) AS executor_id FROM engine_steps
WHERE status = 'running' AND executor_id IS NOT NULL;

-- name: ListRunningReads :many
-- The running reads of an executor in runs that ended.
SELECT engine_steps.* FROM engine_steps
CROSS JOIN engine_runs ON engine_runs.id = engine_steps.run_id
WHERE engine_steps.status = 'running' AND engine_steps.effect = 'read'
  AND engine_steps.executor_id = sqlc.arg(executor_id) AND engine_runs.ended_at IS NOT NULL
ORDER BY engine_steps.run_id, engine_steps.seq;

-- name: ListRunningExecutorsOfRun :many
-- The executors that have a running read in the run.
SELECT DISTINCT CAST(executor_id AS TEXT) AS executor_id FROM engine_steps
WHERE status = 'running' AND effect = 'read' AND executor_id IS NOT NULL AND +run_id = sqlc.arg(run_id);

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
-- Not those that the pass has or had: a pass gets a step once. (A count, because sqlc does
-- not see the parameters in a NOT EXISTS.)
SELECT * FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(run_id) AND engine_steps.occurrence = sqlc.arg(occurrence)
  AND engine_steps.step_key >= sqlc.arg(from_key) AND engine_steps.step_key < sqlc.arg(to_key)
  AND engine_steps.pass_id <> sqlc.arg(pass_id)
  AND (SELECT count(*) FROM engine_taken_calls
       WHERE engine_taken_calls.run_id = engine_steps.run_id AND engine_taken_calls.seq = engine_steps.seq
         AND engine_taken_calls.pass_id = sqlc.arg(pass_id)) = 0
ORDER BY seq;

-- name: ListOpenWrites :many
SELECT * FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND status IN ('running', 'in_doubt') AND effect = 'write'
  AND step_key >= sqlc.arg(from_key) AND step_key < sqlc.arg(to_key)
ORDER BY seq;

-- name: ListStepsDenied :many
-- The steps for which the pass was denied. They are few, unlike the steps of a call key:
-- the + keeps SQLite from searching by the key.
SELECT * FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(run_id)
  AND engine_steps.seq IN (
      SELECT engine_denied_calls.seq FROM engine_denied_calls
      WHERE engine_denied_calls.run_id = sqlc.arg(run_id) AND engine_denied_calls.pass_id = sqlc.arg(pass_id))
  AND +engine_steps.step_key >= CAST(sqlc.arg(from_key) AS TEXT)
  AND +engine_steps.step_key < CAST(sqlc.arg(to_key) AS TEXT)
ORDER BY seq;

-- name: ListStepsOwed :many
-- ListStepsDenied without the steps that the pass got: a call of it took them over
-- (engine_taken_calls has a row for each time that a step changed hands), or had them before. A
-- pass that began the step itself and was denied for it is owed it too: its agent saw a denial,
-- and the outcome can come from somebody else. So is a pass whose call holds the step and was
-- denied: its agent did not get the answer.
SELECT * FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(run_id)
  AND engine_steps.seq IN (
      SELECT engine_denied_calls.seq FROM engine_denied_calls
      WHERE engine_denied_calls.run_id = sqlc.arg(run_id) AND engine_denied_calls.pass_id = sqlc.arg(pass_id))
  AND +engine_steps.step_key >= CAST(sqlc.arg(from_key) AS TEXT)
  AND +engine_steps.step_key < CAST(sqlc.arg(to_key) AS TEXT)
  AND ((SELECT count(*) FROM engine_denied_calls
        WHERE engine_denied_calls.run_id = engine_steps.run_id
          AND engine_denied_calls.client_call_id = engine_steps.client_call_id
          AND engine_denied_calls.pass_id = sqlc.arg(pass_id)) = 1
    OR (SELECT count(*) FROM engine_taken_calls
        WHERE engine_taken_calls.run_id = engine_steps.run_id AND engine_taken_calls.seq = engine_steps.seq
          AND (engine_taken_calls.pass_id = sqlc.arg(pass_id) OR engine_steps.pass_id = sqlc.arg(pass_id))) = 0)
ORDER BY seq;

-- name: ListUnsettledCalls :many
-- The steps of every run that can settle another call of the pass with a step key in
-- [from_key, to_key): its writes that are in doubt, and ListStepsOwed without those that did not run. The + keeps
-- SQLite from searching each run by the key.
SELECT engine_steps.run_id, engine_steps.step_key FROM engine_steps
WHERE engine_steps.status = 'in_doubt' AND engine_steps.pass_id = sqlc.arg(pass_id)
  AND +engine_steps.step_key >= CAST(sqlc.arg(from_key) AS TEXT)
  AND +engine_steps.step_key < CAST(sqlc.arg(to_key) AS TEXT)
UNION ALL
SELECT engine_steps.run_id, engine_steps.step_key FROM engine_denied_calls
JOIN engine_steps ON engine_steps.run_id = engine_denied_calls.run_id AND engine_steps.seq = engine_denied_calls.seq
WHERE engine_denied_calls.pass_id = sqlc.arg(pass_id)
  AND +engine_steps.step_key >= CAST(sqlc.arg(from_key) AS TEXT)
  AND +engine_steps.step_key < CAST(sqlc.arg(to_key) AS TEXT)
  AND engine_steps.status IN ('running', 'in_doubt', 'completed', 'replayed', 'failed')
  AND (engine_denied_calls.client_call_id = engine_steps.client_call_id
    OR (SELECT count(*) FROM engine_taken_calls
        WHERE engine_taken_calls.run_id = engine_steps.run_id AND engine_taken_calls.seq = engine_steps.seq
          AND (engine_taken_calls.pass_id = sqlc.arg(pass_id) OR engine_steps.pass_id = sqlc.arg(pass_id))) = 0)
ORDER BY 1 DESC;

-- name: CountCallsWithID :one
-- 1 when the server answered a begin of this call in the run, and 0 when not.
SELECT CAST(
    (SELECT count(*) FROM engine_steps s WHERE s.run_id = sqlc.arg(run_id) AND s.client_call_id = sqlc.arg(client_call_id))
  + (SELECT count(*) FROM engine_taken_calls t WHERE t.run_id = sqlc.arg(run_id) AND t.client_call_id = sqlc.arg(client_call_id))
  + (SELECT count(*) FROM engine_denied_calls d WHERE d.run_id = sqlc.arg(run_id) AND d.client_call_id = sqlc.arg(client_call_id))
AS INTEGER);

-- name: GetLastStepEnd :one
-- The last call of the agent: an undo is none.
SELECT ended_at FROM engine_steps
WHERE run_id = ? AND ended_at IS NOT NULL AND kind <> 'undo'
ORDER BY ended_at DESC
LIMIT 1;

-- name: NextPassWithOutcomes :one
-- The passes of a run one by one, each with one search: a run has few of them, and each can
-- have thousands of steps.
SELECT CAST(pass_id AS TEXT) FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND pass_id > sqlc.arg(after_pass_id)
  AND status IN ('completed', 'replayed', 'failed')
ORDER BY pass_id
LIMIT 1;

-- name: CountStepsOfName :one
-- The steps with a name that ran or can run, and the numbers below that of the call for which the
-- pass has their outcome. A step of the pass without an outcome can be one of a call that the
-- program gave up while an answer was on its way.
SELECT count(*) AS steps,
    count(DISTINCT CASE WHEN pass_id = sqlc.arg(pass_id) AND occurrence < sqlc.arg(occurrence)
        AND status IN ('completed', 'replayed', 'failed') THEN occurrence END) AS numbers
FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND kind = sqlc.arg(kind) AND step_name = sqlc.arg(step_name)
  AND step_key >= sqlc.arg(from_key) AND step_key < sqlc.arg(to_key)
  AND status NOT IN ('abandoned', 'superseded');

-- name: GetOldestOutcome :one
-- The oldest step with an outcome for a call that the pass from_pass_id left, and that the
-- pass never had. The index has the steps of a call in seq order, so the search ends at the
-- first one. A read that failed has no outcome: it runs again.
SELECT * FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(run_id) AND engine_steps.pass_id = sqlc.arg(from_pass_id)
  AND engine_steps.status IN ('completed', 'replayed', 'failed')
  AND NOT (engine_steps.effect = 'read' AND (engine_steps.is_error = 1 OR engine_steps.status = 'failed'))
  AND engine_steps.args_hash = sqlc.arg(args_hash) AND engine_steps.tool IS sqlc.narg(tool)
  AND engine_steps.step_name IS sqlc.narg(step_name) AND engine_steps.server IS sqlc.narg(server)
  AND engine_steps.kind = sqlc.arg(kind)
  AND (SELECT count(*) FROM engine_taken_calls
       WHERE engine_taken_calls.run_id = engine_steps.run_id AND engine_taken_calls.seq = engine_steps.seq
         AND engine_taken_calls.pass_id = sqlc.arg(pass_id)) = 0
ORDER BY engine_steps.seq
LIMIT 1;

-- name: ListLastOutcomes :many
-- The equal calls of the pass that ended after a time. An agent can make one call thousands of
-- times, so this looks at the last 200: the index has them in that order.
SELECT * FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(run_id) AND engine_steps.ended_at > sqlc.arg(ended_after)
  AND engine_steps.seq IN (
      SELECT last.seq FROM engine_steps AS last
      WHERE last.run_id = sqlc.arg(run_id) AND last.pass_id = sqlc.arg(pass_id)
        AND last.status IN ('completed', 'replayed', 'failed')
        AND last.args_hash = sqlc.arg(args_hash) AND last.tool IS sqlc.narg(tool)
        AND last.step_name IS sqlc.narg(step_name)
      ORDER BY last.seq DESC
      LIMIT 200);

-- name: InsertPassCall :exec
-- Two calls of a pass can wait for the decision on one step, and each keeps it.
INSERT INTO engine_pass_calls (run_id, pass_id, called, began, args_hash, seq)
VALUES (sqlc.arg(run_id), sqlc.arg(pass_id), sqlc.arg(called), sqlc.arg(began), sqlc.arg(args_hash), sqlc.arg(seq))
ON CONFLICT DO NOTHING;

-- name: ListOtherRunsOfCall :many
-- The newest other runs in which the pass began an equal call. A run has a row for each step.
SELECT DISTINCT engine_pass_calls.run_id FROM engine_pass_calls
WHERE engine_pass_calls.pass_id = sqlc.arg(pass_id) AND engine_pass_calls.called = sqlc.arg(called)
  AND engine_pass_calls.args_hash = sqlc.arg(args_hash) AND engine_pass_calls.began = 1
  AND engine_pass_calls.run_id <> sqlc.arg(run_id)
ORDER BY engine_pass_calls.run_id DESC
LIMIT 20;

-- name: DeletePassCall :exec
DELETE FROM engine_pass_calls
WHERE run_id = sqlc.arg(run_id) AND pass_id = sqlc.arg(pass_id) AND called = sqlc.arg(called)
  AND began = sqlc.arg(began) AND args_hash = sqlc.arg(args_hash) AND seq = sqlc.arg(seq);

-- name: GetPassCall :one
-- The first step of the pass for the call. A step that another call waited for can be abandoned
-- later: it did not run, so it was given to nobody.
SELECT engine_pass_calls.seq FROM engine_pass_calls
WHERE engine_pass_calls.run_id = sqlc.arg(run_id) AND engine_pass_calls.pass_id = sqlc.arg(pass_id)
  AND engine_pass_calls.called = sqlc.arg(called)
  AND engine_pass_calls.began = sqlc.arg(began) AND engine_pass_calls.args_hash = sqlc.arg(args_hash)
  AND (SELECT count(*) FROM engine_steps
       WHERE engine_steps.run_id = engine_pass_calls.run_id AND engine_steps.seq = engine_pass_calls.seq
         AND engine_steps.status = 'abandoned') = 0
ORDER BY engine_pass_calls.seq
LIMIT 1;

-- name: GetPassCallWithAnyArgs :one
SELECT seq FROM engine_pass_calls
WHERE run_id = sqlc.arg(run_id) AND pass_id = sqlc.arg(pass_id) AND called = sqlc.arg(called)
  AND began = sqlc.arg(began)
LIMIT 1;

-- name: InsertTakenCall :exec
INSERT INTO engine_taken_calls (run_id, client_call_id, pass_id, seq)
VALUES (sqlc.arg(run_id), sqlc.arg(client_call_id), sqlc.arg(pass_id), sqlc.arg(seq));

-- name: GetTakenCall :one
SELECT * FROM engine_taken_calls WHERE run_id = ? AND client_call_id = ?;

-- name: InsertDeniedCall :exec
-- A call whose answer is lost twice, on the way to the caller and then to the agent, has its
-- row already.
INSERT INTO engine_denied_calls (run_id, client_call_id, pass_id, seq)
VALUES (sqlc.arg(run_id), sqlc.arg(client_call_id), sqlc.arg(pass_id), sqlc.arg(seq))
ON CONFLICT (run_id, client_call_id) DO NOTHING;

-- name: GetDeniedCall :one
SELECT * FROM engine_denied_calls WHERE run_id = ? AND client_call_id = ?;

-- name: DeleteDeniedCall :exec
DELETE FROM engine_denied_calls WHERE run_id = ? AND client_call_id = ?;

-- name: GetReplayHit :one
-- The oldest step of the replay set with an outcome for the call, which no step of the replay
-- run consumed: none has it as its source_seq. (A count, because sqlc does not see the
-- parameters in a NOT EXISTS, and the slice last, because sqlc
-- numbers the parameters.) A read that failed has no outcome and runs again, unless the fork
-- put an output in its place.
SELECT * FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(source_run_id) AND engine_steps.seq <= sqlc.arg(through_seq)
  AND engine_steps.status IN ('completed', 'replayed', 'failed')
  AND engine_steps.server IS sqlc.narg(server) AND engine_steps.tool IS sqlc.narg(tool)
  AND engine_steps.args_hash = sqlc.arg(args_hash) AND engine_steps.step_name IS sqlc.narg(step_name)
  AND engine_steps.kind = sqlc.arg(kind)
  AND (SELECT count(*) FROM engine_steps AS consumer
       WHERE consumer.run_id = sqlc.arg(run_id) AND consumer.source_seq = engine_steps.seq) = 0
  AND (NOT (engine_steps.effect = 'read' AND (engine_steps.is_error = 1 OR engine_steps.status = 'failed'))
    OR engine_steps.seq IN (sqlc.slice(overridden)))
ORDER BY engine_steps.seq
LIMIT 1;

-- name: CountReplayedWrites :one
-- The writes of the replay set that are equal to the call, that ran, may have run or can still run,
-- and that no step of the replay run consumed. The + keeps SQLite on idx_engine_steps_match: by
-- the primary key it reads the whole run.
SELECT count(*) FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(source_run_id) AND +engine_steps.seq <= sqlc.arg(through_seq)
  AND engine_steps.status IN ('completed', 'replayed', 'failed', 'running', 'in_doubt', 'awaiting_gate', 'pending')
  AND engine_steps.effect = 'write' AND engine_steps.kind = sqlc.arg(kind)
  AND engine_steps.server IS sqlc.narg(server) AND engine_steps.tool IS sqlc.narg(tool)
  AND engine_steps.args_hash = sqlc.arg(args_hash) AND engine_steps.step_name IS sqlc.narg(step_name)
  AND (SELECT count(*) FROM engine_steps AS consumer
       WHERE consumer.run_id = sqlc.arg(run_id) AND consumer.source_seq = engine_steps.seq) = 0;

-- name: ListReplayCandidates :many
-- The steps of the replay set with an outcome that the call can use in place of its own: of
-- the same tool or step name, with any arguments, and not consumed. The oldest first.
SELECT engine_steps.seq FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(source_run_id) AND engine_steps.seq <= sqlc.arg(through_seq)
  AND engine_steps.status IN ('completed', 'replayed', 'failed')
  AND engine_steps.server IS sqlc.narg(server) AND engine_steps.tool IS sqlc.narg(tool)
  AND engine_steps.step_name IS sqlc.narg(step_name) AND engine_steps.kind = sqlc.arg(kind)
  AND (SELECT count(*) FROM engine_steps AS consumer
       WHERE consumer.run_id = sqlc.arg(run_id) AND consumer.source_seq = engine_steps.seq) = 0
ORDER BY engine_steps.seq
LIMIT sqlc.arg(max_candidates);

-- name: GetReplayStepLeft :one
-- The first step of the replay set that no step of the replay run consumed (design 3.2). A
-- write of the source without an outcome is left for good: one that runs or is in doubt may
-- have run, and one that waits on a gate or is pending can run once somebody decides. None of
-- them has an outcome to consume. One that waits on a gate of the policy is not left: the replay run
-- has the same policy version, so it asks for that call itself. A step that did not run and will not
-- (abandoned, superseded) and a read without an outcome are not left. A compensation is not a call
-- of the agent.
--
-- What an SDK tool calls, another tool, an MCP tool or a model, has the step name
-- "<step key of the outer call> > <name>".
-- It is not left when the outer call was served: then the outer tool does not run, and nothing
-- makes the inner call. A read that failed and ran again has several steps, so there the name has
-- the occurrence of the outer call in place of the number of its key.
SELECT engine_steps.seq FROM engine_steps
WHERE engine_steps.run_id = sqlc.arg(source_run_id) AND engine_steps.seq <= sqlc.arg(through_seq)
  AND engine_steps.kind <> 'undo'
  AND (SELECT count(*) FROM engine_steps AS outer_step
       JOIN engine_steps AS served ON served.run_id = sqlc.arg(run_id) AND served.source_seq = outer_step.seq
       WHERE engine_steps.kind IN ('tool', 'mcp', 'model') AND outer_step.run_id = engine_steps.run_id
         AND outer_step.step_key = substr(engine_steps.step_name, 1, instr(engine_steps.step_name, ' > ') - 1)) = 0
  AND (SELECT count(*) FROM engine_steps AS served
       JOIN engine_steps AS outer_step ON outer_step.run_id = served.source_run_id AND outer_step.seq = served.source_seq
       WHERE engine_steps.kind IN ('tool', 'mcp', 'model') AND instr(engine_steps.step_name, ' > ') > 0
         AND served.run_id = sqlc.arg(run_id) AND outer_step.effect = 'read'
         AND outer_step.step_name || '#' || outer_step.occurrence
           = substr(engine_steps.step_name, 1, instr(engine_steps.step_name, ' > ') - 1)) = 0
  AND (engine_steps.status IN ('completed', 'replayed', 'failed')
    OR engine_steps.effect = 'write' AND engine_steps.status IN ('running', 'in_doubt', 'awaiting_gate', 'pending'))
  AND (engine_steps.status <> 'awaiting_gate' OR (SELECT count(*) FROM engine_gates
       WHERE engine_gates.id = engine_steps.gate_id AND engine_gates.policy_version IS NOT NULL) = 0)
  AND (SELECT count(*) FROM engine_steps AS consumer
       WHERE consumer.run_id = sqlc.arg(run_id) AND consumer.source_seq = engine_steps.seq) = 0
  AND (NOT (engine_steps.effect = 'read' AND (engine_steps.is_error = 1 OR engine_steps.status = 'failed'))
    OR engine_steps.seq IN (sqlc.slice(overridden)))
ORDER BY engine_steps.seq
LIMIT 1;

-- name: GetReplayConsumer :one
-- The step of the replay run that consumed the recorded step source_seq of its source.
SELECT seq FROM engine_steps
WHERE run_id = sqlc.arg(run_id) AND source_seq = sqlc.arg(source_seq)
LIMIT 1;

-- name: InsertWithdrawnCall :exec
-- An executor that the server does not know has no call.
INSERT INTO engine_withdrawn_calls (executor_id, client_call_id)
SELECT engine_executors.executor_id, CAST(sqlc.arg(client_call_id) AS TEXT) FROM engine_executors
WHERE engine_executors.executor_id = sqlc.arg(executor_id)
ON CONFLICT DO NOTHING;

-- name: CountWithdrawnCall :one
SELECT count(*) FROM engine_withdrawn_calls WHERE executor_id = ? AND client_call_id = ?;

-- name: CountWithdrawals :one
-- The withdrawals of a call by any executor. No index: only a task that waits on the gate of another
-- call asks for it.
SELECT count(*) FROM engine_withdrawn_calls WHERE client_call_id = ?;

-- name: UpsertUnreadAnswer :exec
INSERT INTO engine_unread_answers (run_id, seq, client_call_id, executor_id)
VALUES (sqlc.arg(run_id), sqlc.arg(seq), sqlc.arg(client_call_id), sqlc.arg(executor_id))
ON CONFLICT (run_id, seq) DO UPDATE
SET client_call_id = excluded.client_call_id, executor_id = excluded.executor_id, read_at = NULL;

-- name: SetAnswerRead :exec
UPDATE engine_unread_answers SET read_at = sqlc.arg(read_at)
WHERE run_id = sqlc.arg(run_id) AND seq = sqlc.arg(seq) AND client_call_id = sqlc.arg(client_call_id) AND read_at IS NULL;

-- name: DeleteReadAnswers :exec
DELETE FROM engine_unread_answers WHERE read_at <= sqlc.arg(read_until);

-- name: ListReadSteps :many
-- The steps whose result a call of the pass got, and whose agent has it since a time after this one.
-- The CROSS JOIN makes SQLite start with the few rows on their way (ListUnreadStepsOfOtherRuns), and
-- not with every step of the run: each write asks this, so a long run would get slower with each call.
SELECT sqlc.embed(engine_steps), engine_unread_answers.executor_id, engine_unread_answers.read_at FROM engine_unread_answers
CROSS JOIN engine_steps ON engine_steps.run_id = engine_unread_answers.run_id AND engine_steps.seq = engine_unread_answers.seq
WHERE engine_unread_answers.run_id = sqlc.arg(run_id) AND engine_steps.pass_id = sqlc.arg(pass_id)
  AND engine_steps.client_call_id = engine_unread_answers.client_call_id
  AND engine_unread_answers.read_at > sqlc.arg(read_after)
ORDER BY engine_steps.seq;

-- name: DeleteUnreadAnswer :exec
DELETE FROM engine_unread_answers WHERE run_id = ? AND seq = ? AND client_call_id = ?;

-- name: ListUnreadSteps :many
-- The steps whose result a call of the pass got, when its agent may not have it yet. The CROSS JOIN is
-- there for the reason of ListReadSteps.
SELECT sqlc.embed(engine_steps), engine_unread_answers.executor_id FROM engine_unread_answers
CROSS JOIN engine_steps ON engine_steps.run_id = engine_unread_answers.run_id AND engine_steps.seq = engine_unread_answers.seq
WHERE engine_unread_answers.run_id = sqlc.arg(run_id) AND engine_steps.pass_id = sqlc.arg(pass_id)
  AND engine_steps.client_call_id = engine_unread_answers.client_call_id AND engine_unread_answers.read_at IS NULL
ORDER BY engine_steps.seq;

-- name: ListUnreadStepsOfOtherRuns :many
-- ListUnreadSteps in the other runs. The table has few rows: one for each
-- result that is on its way to an agent, or just came there. The CROSS JOIN makes SQLite start with it.
SELECT sqlc.embed(engine_steps), engine_unread_answers.executor_id FROM engine_unread_answers
CROSS JOIN engine_steps ON engine_steps.run_id = engine_unread_answers.run_id AND engine_steps.seq = engine_unread_answers.seq
WHERE engine_unread_answers.run_id <> sqlc.arg(run_id)
  AND engine_steps.pass_id = sqlc.arg(pass_id)
  AND engine_steps.client_call_id = engine_unread_answers.client_call_id AND engine_unread_answers.read_at IS NULL
ORDER BY engine_steps.run_id, engine_steps.seq;
