-- name: GetSessionByPublicID :one
SELECT * FROM sessions WHERE public_id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = ?;

-- name: RememberDeleted :exec
INSERT INTO deleted_sessions (main_key, deleted_at) VALUES (?, ?);

-- name: IsDeleted :one
SELECT EXISTS (SELECT 1 FROM deleted_sessions WHERE main_key = ?);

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
