-- name: GetSettings :one
SELECT * FROM settings;

-- name: SetHideText :exec
UPDATE settings SET hide_text = sqlc.arg(hide_text);

-- name: SetKeepTextDays :exec
UPDATE settings SET keep_text_days = sqlc.arg(days);

-- name: SetRebuildNeeded :exec
UPDATE settings SET rebuild_needed = sqlc.arg(needed);

-- name: ListConsents :many
SELECT * FROM consents ORDER BY agent;

-- name: DeleteConsents :exec
DELETE FROM consents;

-- name: AddConsent :exec
INSERT INTO consents (agent, given_at) VALUES (?, ?);

-- name: HideTexts :exec
UPDATE texts SET state = 'hidden', text = NULL, cut = 0, masked = 0 WHERE state = 'stored';

-- name: HideCommands :exec
UPDATE commands SET command = NULL, program = NULL, subcommand = NULL, normalized = NULL, evidence = NULL;

-- name: HideRepositories :exec
UPDATE repositories SET name = NULL, path = NULL;

-- name: ReadAllAgain :exec
-- No reader has version 0, so the reader starts again at every file that is still there. A
-- part of a file that a reader found before this no longer fits the offset.
UPDATE sources SET reader_version = 0, read_offset = 0;

-- name: NameMachine :exec
-- The user can give the machine another name, so a name that is there stays.
UPDATE machines SET name = sqlc.arg(name) WHERE here = 1 AND name = '';

-- name: HereHasName :one
SELECT EXISTS (SELECT 1 FROM machines WHERE here = 1 AND name <> '');
