-- name: ListUndoSteps :many
-- The writes of the run and their compensations. A model call has no effect to undo.
SELECT * FROM engine_steps
WHERE run_id = ? AND effect = 'write' AND kind <> 'model'
ORDER BY seq;

-- name: ListUndoItems :many
SELECT * FROM engine_undo_items WHERE run_id = ? ORDER BY seq;

-- name: GetUndoItem :one
SELECT * FROM engine_undo_items WHERE run_id = ? AND seq = ?;

-- name: PutUndoItem :exec
-- A step that a new plan undoes again moves to that plan.
INSERT INTO engine_undo_items (run_id, seq, plan, outcome, note, requested_at, ended_at)
VALUES (
    sqlc.arg(run_id), sqlc.arg(seq), sqlc.arg(plan), sqlc.narg(outcome), sqlc.narg(note),
    sqlc.arg(requested_at), sqlc.narg(ended_at)
)
ON CONFLICT (run_id, seq) DO UPDATE
SET plan = excluded.plan, outcome = excluded.outcome, note = excluded.note,
    requested_at = excluded.requested_at, ended_at = excluded.ended_at;
