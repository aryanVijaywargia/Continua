-- name: AddRepair :one
INSERT INTO repairs (kind, skills, subject, agent, state, started_at, alive_at)
VALUES (sqlc.arg(kind), sqlc.arg(skills), sqlc.arg(subject), sqlc.arg(agent), 'working', sqlc.arg(now), sqlc.arg(now)) RETURNING id;

-- name: RepairIsAlive :execrows
UPDATE repairs SET alive_at = sqlc.arg(now) WHERE id = sqlc.arg(id) AND state = 'working';

-- name: StopDeadRepairs :execrows
UPDATE repairs SET state = 'stopped', ended_at = sqlc.arg(now), decided_at = sqlc.arg(now)
WHERE state = 'working' AND alive_at <= sqlc.arg(before);

-- name: HideNewFiles :exec
-- What an agent wrote because of a finding has words of the sessions. Undo needs the text of a saved one.
DELETE FROM repair_files WHERE repair IN (SELECT id FROM repairs WHERE state = 'ready' AND subject IS NOT NULL);

-- name: HideRepairs :exec
UPDATE repairs SET says = NULL, quote = NULL, line = NULL, state = iif(subject IS NOT NULL AND state = 'ready', 'discarded', state);

-- name: ForgetWordsOfRepair :exec
UPDATE repairs SET says = NULL, line = NULL WHERE id = ?;

-- name: ListWrittenLines :many
SELECT CAST(subject AS TEXT) AS subject, CAST(line AS TEXT) AS line FROM repairs
WHERE state = 'ready' AND subject IS NOT NULL AND line IS NOT NULL ORDER BY id;

-- name: ListSubjects :many
-- What agents work on, or wrote something for that waits or is saved.
SELECT DISTINCT CAST(subject AS TEXT) AS subject FROM repairs WHERE state IN ('working', 'ready', 'saved') AND subject IS NOT NULL;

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
UPDATE repairs SET state = sqlc.arg(state), skills = coalesce(sqlc.narg(skills), skills), says = sqlc.arg(says), line = sqlc.arg(line), problem = sqlc.arg(problem), quote = sqlc.arg(quote), ended_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = 'working';

-- name: DiscardOlderCompared :exec
UPDATE repairs SET state = 'discarded', line = NULL, says = NULL, decided_at = sqlc.arg(now)
WHERE kind = 'compare_rules' AND state = 'ready' AND repairs.id < sqlc.arg(id)
  AND subject = (SELECT newer.subject FROM repairs AS newer WHERE newer.id = sqlc.arg(id) AND newer.kind = 'compare_rules');

-- name: DecideRepair :exec
UPDATE repairs SET state = sqlc.arg(state), decided_at = sqlc.arg(now), ended_at = coalesce(ended_at, sqlc.arg(now))
WHERE id = sqlc.arg(id);
