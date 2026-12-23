-- Which project folders are one project.

-- name: AddRemote :execrows
-- A history says where the repository was when the session began, and a folder that is there knows better.
UPDATE repositories SET remote = sqlc.arg(remote) WHERE id = sqlc.arg(id) AND (remote IS NULL OR remote = 'hidden');

-- name: SetRemote :exec
UPDATE repositories SET remote = sqlc.arg(remote) WHERE id = sqlc.arg(id);

-- name: SetTemporary :exec
UPDATE repositories SET temporary = sqlc.arg(temporary) WHERE id = sqlc.arg(id);

-- name: ListProjectsWithUse :many
-- Every project, with the last time that an agent did something in it.
SELECT repositories.id, repositories.path, repositories.remote, repositories.temporary,
       CAST(coalesce(max(sessions.last_activity_at), 0) AS INTEGER) AS last_used
FROM repositories
LEFT JOIN repositories AS folder ON folder.project = repositories.id
LEFT JOIN sessions ON sessions.repository = folder.id
WHERE coalesce(repositories.project, repositories.id) = repositories.id
GROUP BY repositories.id
ORDER BY repositories.id;

-- name: ListJoined :many
SELECT joined_projects.project, repositories.id, repositories.name, repositories.path, repositories.temporary
FROM joined_projects JOIN repositories ON repositories.id = joined_projects.other
ORDER BY joined_projects.project;

-- name: ListSame :many
SELECT * FROM same_projects ORDER BY project, other;

-- name: KeepAlone :exec
-- Continua joins it with no copy from now on.
INSERT INTO same_projects (project, other, same, answered_at) VALUES (sqlc.arg(project), sqlc.arg(project), 0, sqlc.arg(answered_at))
ON CONFLICT DO NOTHING;

-- name: JoinProject :exec
INSERT INTO same_projects (project, other, same, answered_at, automatic) VALUES (?, ?, 1, ?, ?);

-- name: Separate :execrows
DELETE FROM same_projects WHERE project = ? AND same = 1;

-- name: ClearSummaries :exec
UPDATE checkups SET summary = NULL WHERE project = ?;

-- name: DeleteUnusedAnswers :exec
-- One of the two can come back, with its next session.
DELETE FROM same_projects
WHERE project NOT IN (SELECT id FROM repositories) AND other NOT IN (SELECT id FROM repositories);
