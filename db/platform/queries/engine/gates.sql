-- name: InsertGate :one
INSERT INTO engine_gates (
    id, project_id, kind, status, run_id, seq, origin_run_id, server, tool, args_hash, input_ref,
    candidates, policy_version, policy_rule, on_timeout, requested_at, expires_at, decision_id,
    verdict, scope, edited_input_ref, supplied_output_ref, candidate_seq, comment, decided_by,
    decided_at, consumed_run_id, consumed_seq
) VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(kind), sqlc.arg(status), sqlc.arg(run_id),
    sqlc.arg(seq), sqlc.arg(origin_run_id), sqlc.narg(server), sqlc.narg(tool), sqlc.narg(args_hash),
    sqlc.narg(input_ref), sqlc.narg(candidates), sqlc.narg(policy_version), sqlc.narg(policy_rule),
    sqlc.arg(on_timeout), sqlc.arg(requested_at), sqlc.arg(expires_at), sqlc.narg(decision_id),
    sqlc.narg(verdict), sqlc.narg(scope), sqlc.narg(edited_input_ref), sqlc.narg(supplied_output_ref),
    sqlc.narg(candidate_seq), sqlc.narg(comment), sqlc.narg(decided_by), sqlc.narg(decided_at),
    sqlc.narg(consumed_run_id), sqlc.narg(consumed_seq)
)
RETURNING *;

-- name: GetGate :one
SELECT * FROM engine_gates WHERE id = ?;

-- name: GetProjectGate :one
SELECT * FROM engine_gates WHERE id = sqlc.arg(id) AND project_id = sqlc.arg(project_id);

-- name: ListRunGates :many
-- The gates that the run holds or opened.
SELECT * FROM engine_gates
WHERE run_id = sqlc.arg(run_id) OR origin_run_id = sqlc.arg(run_id)
ORDER BY requested_at, id;

-- name: ListGates :many
-- Newest first, or with by_expiry the gate that expires first. A NULL filter matches every
-- gate. The status filter checks expiry on read: a pending gate whose expires_at is not
-- after now counts as expired. The filters bind as text, so that they can be NULL; the
-- run_id column is a uuid.UUID otherwise. sqlc finds no argument in an ORDER BY, so
-- by_expiry comes from a table of one row.
SELECT engine_gates.* FROM engine_gates, (SELECT CAST(sqlc.arg(by_expiry) AS BOOLEAN) AS by_expiry) AS list
WHERE project_id = sqlc.arg(project_id)
  AND (CASE WHEN status = 'pending' AND expires_at <= sqlc.arg(now) THEN 'expired' ELSE status END
         = CAST(sqlc.narg(status) AS TEXT) OR sqlc.narg(status) IS NULL)
  AND (kind = sqlc.narg(kind) OR sqlc.narg(kind) IS NULL)
  AND (run_id = CAST(sqlc.narg(run_id) AS TEXT) OR sqlc.narg(run_id) IS NULL)
ORDER BY CASE WHEN list.by_expiry THEN expires_at END, requested_at DESC, id DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountGates :one
-- The filters of ListGates.
SELECT count(*) FROM engine_gates
WHERE project_id = sqlc.arg(project_id)
  AND (CASE WHEN status = 'pending' AND expires_at <= sqlc.arg(now) THEN 'expired' ELSE status END
         = CAST(sqlc.narg(status) AS TEXT) OR sqlc.narg(status) IS NULL)
  AND (kind = sqlc.narg(kind) OR sqlc.narg(kind) IS NULL)
  AND (run_id = CAST(sqlc.narg(run_id) AS TEXT) OR sqlc.narg(run_id) IS NULL);

-- name: UpdateGate :one
-- Writes the columns that change after a gate opens: its status, its holder with the
-- holder's project and the terms of its policy, its decision and the step that consumed it.
UPDATE engine_gates
SET status = sqlc.arg(status),
    project_id = sqlc.arg(project_id),
    run_id = sqlc.arg(run_id),
    seq = sqlc.arg(seq),
    policy_version = sqlc.narg(policy_version),
    policy_rule = sqlc.narg(policy_rule),
    on_timeout = sqlc.arg(on_timeout),
    expires_at = sqlc.arg(expires_at),
    decision_id = sqlc.narg(decision_id),
    verdict = sqlc.narg(verdict),
    scope = sqlc.narg(scope),
    edited_input_ref = sqlc.narg(edited_input_ref),
    supplied_output_ref = sqlc.narg(supplied_output_ref),
    candidate_seq = sqlc.narg(candidate_seq),
    comment = sqlc.narg(comment),
    decided_by = sqlc.narg(decided_by),
    decided_at = sqlc.narg(decided_at),
    consumed_run_id = sqlc.narg(consumed_run_id),
    consumed_seq = sqlc.narg(consumed_seq)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: ListKeyingsOfGates :many
-- How the runs with a gate of the tool that ListAdoptableGates can return leave arguments out of the
-- key of a call. No join, as in GetPassExecutor.
SELECT DISTINCT (SELECT engine_runs.policy_version FROM engine_runs WHERE engine_runs.id = engine_gates.run_id) AS policy_version,
    (SELECT engine_runs.mcp_ignore_args FROM engine_runs WHERE engine_runs.id = engine_gates.run_id) AS mcp_ignore_args
FROM engine_gates
WHERE engine_gates.server IS sqlc.narg(server) AND engine_gates.tool IS sqlc.narg(tool)
  AND engine_gates.status IN ('pending', 'approved', 'rejected')
  AND engine_gates.kind = sqlc.arg(gate_kind) AND engine_gates.expires_at > sqlc.arg(now);

-- name: ListAdoptableGates :many
-- The gates of an equal call that can still get an answer from them: nobody claimed the
-- decision, and their time has not passed. The step that holds the gate waits, or its caller
-- gave it up. A NULL in_run matches the gates of every run. Decided gates come first, then the
-- oldest. A user who cancelled a run wants nothing of it to run, also with an approval.
SELECT engine_gates.* FROM engine_gates
JOIN engine_steps ON engine_steps.run_id = engine_gates.run_id AND engine_steps.seq = engine_gates.seq
JOIN engine_runs ON engine_runs.id = engine_gates.run_id
WHERE engine_gates.server IS sqlc.narg(server) AND engine_gates.tool IS sqlc.narg(tool)
  AND engine_gates.args_hash = sqlc.arg(args_hash)
  AND engine_gates.status IN ('pending', 'approved', 'rejected')
  AND engine_gates.kind = sqlc.arg(gate_kind) AND engine_gates.expires_at > sqlc.arg(now)
  AND (engine_gates.run_id = CAST(sqlc.narg(in_run) AS TEXT) OR sqlc.narg(in_run) IS NULL)
  AND engine_steps.kind = sqlc.arg(kind) AND engine_steps.step_name IS sqlc.narg(step_name)
  AND engine_steps.status IN ('awaiting_gate', 'abandoned') AND engine_runs.status <> 'cancelled'
ORDER BY engine_gates.status = 'pending', engine_gates.requested_at, engine_gates.id;

-- name: ListRunApprovals :many
-- The approvals of a policy that also cover later calls of their run, such as this one. An equal
-- call has the arguments of run_tool_args, and any call of the tool is one of run_tool; a step without
-- a tool is known by its name. The rule is the one that asks for an approval of this call.
SELECT engine_gates.* FROM engine_gates
JOIN engine_steps ON engine_steps.run_id = engine_gates.run_id AND engine_steps.seq = engine_gates.seq
WHERE engine_gates.run_id = sqlc.arg(run_id) AND engine_gates.kind = 'approval'
  AND engine_gates.verdict = 'approve' AND engine_gates.status IN ('approved', 'consumed')
  AND engine_gates.edited_input_ref IS NULL
  AND engine_gates.server IS sqlc.narg(server) AND engine_gates.tool IS sqlc.narg(tool)
  AND engine_gates.policy_version = sqlc.arg(policy_version) AND engine_gates.policy_rule IS sqlc.narg(policy_rule)
  AND engine_steps.kind = sqlc.arg(kind)
  AND (engine_gates.scope = 'run_tool_args' AND engine_gates.args_hash = sqlc.arg(args_hash)
         AND engine_steps.step_name IS sqlc.narg(step_name)
    OR engine_gates.scope = 'run_tool' AND (engine_gates.tool IS NOT NULL OR engine_steps.step_name IS sqlc.narg(step_name)))
ORDER BY engine_gates.decided_at, engine_gates.id;

-- name: NarrowGateScopes :exec
-- The decisions on the gates of the step cover only the call that they were for.
UPDATE engine_gates SET scope = 'once'
WHERE run_id = sqlc.arg(run_id) AND seq = sqlc.arg(seq) AND scope <> 'once';

-- name: ListOpenRunGates :many
-- The gates that the run holds and that wait for a decision. A gate whose time passed does
-- not wait any more, also when no write recorded that it expired. An undo goes on after the end
-- of the run, so the gate of a compensation is not here.
SELECT engine_gates.id FROM engine_gates
JOIN engine_steps ON engine_steps.run_id = engine_gates.run_id AND engine_steps.seq = engine_gates.seq
WHERE engine_gates.run_id = sqlc.arg(run_id) AND engine_gates.status = 'pending'
  AND engine_gates.expires_at > sqlc.arg(now) AND engine_steps.kind <> 'undo'
ORDER BY engine_gates.requested_at, engine_gates.id;

-- name: ListOpenProgramGates :many
-- The gates of ListOpenRunGates that only this run can use: those of the calls of an SDK program. A
-- later run can take the gate of an equal MCP call over (ListAdoptableGates).
SELECT engine_gates.id, engine_gates.seq FROM engine_gates
JOIN engine_steps ON engine_steps.run_id = engine_gates.run_id AND engine_steps.seq = engine_gates.seq
WHERE engine_gates.run_id = sqlc.arg(run_id) AND engine_gates.status = 'pending'
  AND engine_gates.expires_at > sqlc.arg(now) AND engine_steps.kind NOT IN ('undo', 'mcp')
ORDER BY engine_gates.requested_at, engine_gates.id;

-- name: ListExpiredGates :many
-- The first gates whose time passed and that no write recorded as expired.
SELECT id FROM engine_gates
WHERE status = 'pending' AND expires_at <= sqlc.arg(now)
ORDER BY expires_at, id
LIMIT sqlc.arg(max_gates);

-- name: ListNextGateExpiry :many
-- When the next pending gate expires, in the past for one that no write recorded. No row
-- without a pending gate.
SELECT expires_at FROM engine_gates WHERE status = 'pending' ORDER BY expires_at LIMIT 1;
