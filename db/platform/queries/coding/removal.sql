-- name: GetSessionByPublicID :one
SELECT * FROM sessions WHERE public_id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = ?;

-- name: RememberDeleted :exec
INSERT INTO deleted_sessions (main_key, deleted_at) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: RememberDeletedFiles :exec
-- A subagent can be in the wrong session until the files of its parents are there, so each file
-- counts as deleted, not only the main one.
INSERT INTO deleted_sessions (main_key, deleted_at)
SELECT sources.file_key, sqlc.arg(deleted_at) FROM sources WHERE sources.session = sqlc.arg(session)
ON CONFLICT DO NOTHING;

-- name: IsDeleted :one
SELECT EXISTS (SELECT 1 FROM deleted_sessions WHERE main_key IN (sqlc.arg(main_key), sqlc.arg(file_key)));

-- name: ListDeleted :many
SELECT main_key FROM deleted_sessions;

-- name: ExpireTexts :execrows
UPDATE texts SET state = 'expired', text = NULL, cut = 0, masked = 0 WHERE state = 'stored' AND at < sqlc.arg(before);

-- name: HasOldText :one
SELECT EXISTS (SELECT 1 FROM texts WHERE source = sqlc.arg(source) AND state = 'stored' AND at < sqlc.arg(before));

-- name: ExpireCommands :execrows
UPDATE commands SET command = NULL, program = NULL, subcommand = NULL, normalized = NULL, evidence = NULL
WHERE command IS NOT NULL
  AND EXISTS (SELECT 1 FROM steps WHERE steps.source = commands.source AND steps.seq = commands.seq
              AND steps.started_at < sqlc.arg(before));

-- name: ExpireRepositories :execrows
-- A session without activity yet has only the start of its file, and that is as old as the file.
UPDATE repositories SET name = NULL, path = NULL
WHERE path IS NOT NULL AND repositories.id NOT IN (
    SELECT sessions.repository FROM sessions
    WHERE sessions.repository IS NOT NULL AND coalesce(
        sessions.last_activity_at,
        (SELECT max(sources.modified_at) FROM sources WHERE sources.session = sessions.id)) >= CAST(sqlc.arg(before) AS INTEGER));
