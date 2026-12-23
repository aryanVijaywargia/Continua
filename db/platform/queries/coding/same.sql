-- Which project folders are one project.

-- name: AddRemote :exec
-- A history says where the repository was when the session began, and a folder that is there knows better.
UPDATE repositories SET remote = coalesce(remote, sqlc.arg(remote)) WHERE id = sqlc.arg(id);

-- name: SetRemote :exec
UPDATE repositories SET remote = sqlc.arg(remote) WHERE id = sqlc.arg(id);

-- name: ListRemotes :many
SELECT id, CAST(remote AS TEXT) AS remote FROM repositories
WHERE remote IS NOT NULL AND coalesce(project, id) = id ORDER BY id;

-- name: ListContinuedProjects :many
-- The projects with a session that goes on from one of another project.
SELECT DISTINCT CAST(coalesce(older.project, older.id) AS TEXT) AS older, CAST(coalesce(newer.project, newer.id) AS TEXT) AS newer
FROM sessions
JOIN sessions AS before ON before.id = sessions.continued_from
JOIN repositories AS older ON older.id = before.repository
JOIN repositories AS newer ON newer.id = sessions.repository
WHERE coalesce(older.project, older.id) <> coalesce(newer.project, newer.id);

-- name: ListJoined :many
SELECT joined_projects.project, repositories.id, repositories.name, repositories.path
FROM joined_projects JOIN repositories ON repositories.id = joined_projects.other
ORDER BY joined_projects.project;

-- name: ListApart :many
SELECT project, other FROM same_projects WHERE same = 0;

-- name: ForgetAnswer :exec
DELETE FROM same_projects
WHERE project = sqlc.arg(one) AND other = sqlc.arg(two) OR project = sqlc.arg(two) AND other = sqlc.arg(one);

-- name: AnswerSame :exec
INSERT INTO same_projects (project, other, same, answered_at) VALUES (?, ?, ?, ?);

-- name: Separate :execrows
DELETE FROM same_projects WHERE project = ? AND same = 1;

-- name: ClearSummaries :exec
UPDATE checkups SET summary = NULL WHERE project = ?;

-- name: DeleteUnusedAnswers :exec
-- One of the two can come back, with its next session.
DELETE FROM same_projects
WHERE project NOT IN (SELECT id FROM repositories) AND other NOT IN (SELECT id FROM repositories);
