-- name: AddRepair :one
INSERT INTO repairs (kind, skills, agent, state, started_at) VALUES (?, ?, ?, 'working', ?) RETURNING id;

-- name: ListRepairs :many
SELECT * FROM repairs
WHERE state IN ('working', 'ready', 'saved') OR started_at >= sqlc.arg(since)
ORDER BY id DESC LIMIT 200;

-- name: GetRepair :one
SELECT * FROM repairs WHERE id = ?;

-- name: ListRepairFiles :many
SELECT * FROM repair_files WHERE repair = ? ORDER BY place;

-- name: AddRepairFile :exec
INSERT INTO repair_files (repair, place, skill, file, project, before, after) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: DeleteRepairFiles :exec
DELETE FROM repair_files WHERE repair = ?;

-- name: SetRepairFileSaved :exec
UPDATE repair_files SET saved = sqlc.arg(saved) WHERE repair = sqlc.arg(repair) AND place = sqlc.arg(place);

-- name: EndRepair :execrows
UPDATE repairs SET state = sqlc.arg(state), says = sqlc.arg(says), problem = sqlc.arg(problem), ended_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = 'working';

-- name: DecideRepair :exec
UPDATE repairs SET state = sqlc.arg(state), decided_at = sqlc.arg(now), ended_at = coalesce(ended_at, sqlc.arg(now))
WHERE id = sqlc.arg(id);
