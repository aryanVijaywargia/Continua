-- name: ListSetupChanges :many
SELECT * FROM setup_changes ORDER BY at DESC, id DESC;

-- name: AddSetupChange :one
INSERT INTO setup_changes (item, agent, kind, name, project, subject, state, edit, at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: SetSetupEdit :exec
UPDATE setup_changes SET edit = ? WHERE id = ?;

-- name: DeleteSetupChange :exec
DELETE FROM setup_changes WHERE id = ?;

-- name: EndSetupChange :exec
-- It leaves nothing to undo.
UPDATE setup_changes SET state = 'back', edit = NULL, undone_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state <> 'back';

-- name: EndSetupChanges :exec
-- It ends the changes of an item before this one.
UPDATE setup_changes SET state = 'back', edit = NULL, undone_at = sqlc.arg(now)
WHERE item = sqlc.arg(item) AND id < sqlc.arg(before) AND state <> 'back';
