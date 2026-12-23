-- name: GetSessionByPublicID :one
SELECT * FROM sessions WHERE public_id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = ?;

-- name: RememberDeleted :exec
-- Comes after RememberDeletedFiles, which has added the main file when it was there.
INSERT INTO deleted_sessions (main_key, deleted_at, only_subagents) VALUES (?, ?, 1) ON CONFLICT DO NOTHING;

-- name: RememberDeletedFile :exec
INSERT INTO deleted_sessions (main_key, deleted_at) VALUES (?, ?) ON CONFLICT DO UPDATE SET only_subagents = 0;

-- name: RememberDeletedFiles :exec
-- A subagent can be in the wrong session until the files of its parents are there, so each file
-- counts as deleted, not only the main one.
INSERT INTO deleted_sessions (main_key, deleted_at)
SELECT sources.file_key, sqlc.arg(deleted_at) FROM sources WHERE sources.session = sqlc.arg(session)
ON CONFLICT DO UPDATE SET only_subagents = 0;

-- name: GetMainKeyOfFile :one
SELECT sessions.main_key FROM sources JOIN sessions ON sessions.id = sources.session WHERE sources.file_key = ?;

-- name: IsDeleted :one
SELECT EXISTS (SELECT 1 FROM deleted_sessions WHERE main_key = sqlc.arg(main_key) OR main_key = sqlc.arg(file_key) AND only_subagents = 0);

-- name: ListDeleted :many
SELECT main_key, only_subagents FROM deleted_sessions;

-- name: ExpireTexts :execrows
UPDATE texts SET state = 'expired', text = NULL, cut = 0, masked = 0 WHERE state = 'stored' AND at < sqlc.arg(before);

-- name: HasOldText :one
SELECT EXISTS (SELECT 1 FROM texts WHERE source = sqlc.arg(source) AND state = 'stored' AND at < sqlc.arg(before));

-- name: ExpireCommands :execrows
UPDATE commands SET command = NULL, program = NULL, subcommand = NULL, normalized = NULL, evidence = NULL
WHERE command IS NOT NULL
  AND EXISTS (SELECT 1 FROM steps WHERE steps.source = commands.source AND steps.seq = commands.seq
              AND steps.started_at < sqlc.arg(before));

-- name: ClearSummariesOfSession :exec
-- A summary can be about the session, also that of a project which the user joined with its own.
UPDATE checkups SET summary = NULL WHERE checkups.project IN (
    SELECT coalesce(repositories.project, repositories.id) FROM sessions
    JOIN repositories ON repositories.id = sessions.repository WHERE sessions.id = sqlc.arg(session)
    UNION
    SELECT joined_projects.other FROM sessions
    JOIN repositories ON repositories.id = sessions.repository
    JOIN joined_projects ON joined_projects.project = coalesce(repositories.project, repositories.id)
    WHERE sessions.id = sqlc.arg(session));

-- name: DeleteUnusedCheckups :exec
DELETE FROM checkups WHERE checkups.project NOT IN (
    SELECT coalesce(repositories.project, repositories.id) FROM sessions
    JOIN repositories ON repositories.id = sessions.repository);

-- name: ExpireSummaries :execrows
UPDATE checkups SET summary = NULL WHERE summary IS NOT NULL AND at < sqlc.arg(before);

-- name: ExpireRepositories :execrows
-- The name stays, because a list of projects without names is of no use; only hide_text and
-- the last session take it away. A project keeps its path while one of its folders does. A
-- session without activity yet has only the start of its file, and that is as old as the file.
UPDATE repositories SET path = NULL
WHERE path IS NOT NULL AND repositories.id NOT IN (
    SELECT kept.id FROM sessions
    JOIN repositories AS folder ON folder.id = sessions.repository
    JOIN repositories AS kept ON kept.id = folder.id OR kept.id = folder.project
    WHERE coalesce(
        sessions.last_activity_at,
        (SELECT max(sources.modified_at) FROM sources WHERE sources.session = sessions.id)) >= CAST(sqlc.arg(before) AS INTEGER));
