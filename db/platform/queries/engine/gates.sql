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
-- Writes the columns that change after a gate opens: its status, its holder, its
-- decision and the step that consumed it.
UPDATE engine_gates
SET status = sqlc.arg(status),
    run_id = sqlc.arg(run_id),
    seq = sqlc.arg(seq),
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

-- name: ListOpenRunGates :many
-- The gates that the run holds and that wait for a decision. A gate whose time passed does
-- not wait any more, also when no write recorded that it expired.
SELECT id FROM engine_gates
WHERE run_id = sqlc.arg(run_id) AND status = 'pending' AND expires_at > sqlc.arg(now)
ORDER BY requested_at, id;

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
