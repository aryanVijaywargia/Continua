-- name: GetSession :one
SELECT * FROM sessions WHERE id = $1;

-- name: GetSessionWithTraceCount :one
SELECT s.*,
    (SELECT COUNT(*) FROM traces t WHERE t.session_id = s.id AND t.project_id = s.project_id) as trace_count
FROM sessions s
WHERE s.id = sqlc.arg(id)
  AND (sqlc.narg(project_filter_id)::uuid IS NULL OR s.project_id = sqlc.narg(project_filter_id)::uuid);

-- name: ListSessions :many
SELECT * FROM sessions
WHERE project_id = $1
ORDER BY created_at DESC, id DESC
LIMIT $2 OFFSET $3;

-- name: ListSessionsWithTraceCount :many
SELECT s.*,
    (SELECT COUNT(*) FROM traces t WHERE t.session_id = s.id AND t.project_id = s.project_id) as trace_count
FROM sessions s
WHERE (sqlc.narg(project_filter_id)::uuid IS NULL OR s.project_id = sqlc.narg(project_filter_id)::uuid)
ORDER BY s.created_at DESC, s.id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountSessions :one
SELECT COUNT(*) FROM sessions
WHERE (sqlc.narg(project_filter_id)::uuid IS NULL OR project_id = sqlc.narg(project_filter_id)::uuid);

-- name: CreateSession :one
INSERT INTO sessions (project_id, external_id, name, user_id, metadata)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: UpdateSession :one
UPDATE sessions
SET name = $2, metadata = $3, updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: UpsertSessionContext :one
-- Materialize session context by (project_id, external_id) with first-non-empty-wins
-- conflict semantics: a stored non-empty value is never replaced, missing or empty
-- fields are filled from the incoming trace, and metadata merges additively with the
-- stored keys winning.
--
-- user_name is the one display field materialized into metadata, so it needs the same
-- empty-check name and user_id get from COALESCE(NULLIF(...)): a stored blank is
-- dropped before the merge, otherwise it would win forever and permanently block a
-- real name arriving later. `->>` yields SQL NULL both for a JSON null and for an
-- absent key, and CreateSession/UpdateSession take arbitrary metadata, so the outer
-- COALESCE is what makes a stored `"user_name": null` droppable too. Dropping an
-- absent key is a no-op.
INSERT INTO sessions (project_id, external_id, name, user_id, metadata)
VALUES ($1, $2, sqlc.narg(name), sqlc.narg(user_id), sqlc.arg(metadata))
ON CONFLICT (project_id, external_id) DO UPDATE
SET name = COALESCE(NULLIF(sessions.name, ''), NULLIF(EXCLUDED.name, '')),
    user_id = COALESCE(NULLIF(sessions.user_id, ''), NULLIF(EXCLUDED.user_id, '')),
    metadata = EXCLUDED.metadata || CASE
        WHEN COALESCE(COALESCE(sessions.metadata, '{}'::jsonb) ->> 'user_name', '') = ''
            THEN COALESCE(sessions.metadata, '{}'::jsonb) - 'user_name'
        ELSE COALESCE(sessions.metadata, '{}'::jsonb)
    END,
    updated_at = NOW()
RETURNING *;

-- name: GetSessionWithContext :one
-- The session, when UpsertSessionContext with the same context would change none of its
-- fields. It takes no lock that another ingest waits for, while the upsert locks the row
-- until its batch commits, so batches of one session waited for each other (#315). KEY
-- SHARE only stops a delete of the session before the trace that references it commits.
SELECT * FROM sessions
WHERE project_id = $1 AND external_id = $2
  AND name IS NOT DISTINCT FROM COALESCE(NULLIF(name, ''), NULLIF(sqlc.narg(new_name)::text, ''))
  AND user_id IS NOT DISTINCT FROM COALESCE(NULLIF(user_id, ''), NULLIF(sqlc.narg(new_user_id)::text, ''))
  AND metadata = sqlc.arg(new_metadata)::jsonb || CASE
      WHEN COALESCE(metadata ->> 'user_name', '') = '' THEN metadata - 'user_name'
      ELSE metadata
  END
FOR KEY SHARE;

-- name: GetOrCreateSessionByExternalID :one
-- Upsert a session by (project_id, external_id). Creates if not exists, refreshes updated_at if exists.
INSERT INTO sessions (project_id, external_id)
VALUES ($1, $2)
ON CONFLICT (project_id, external_id) DO UPDATE SET updated_at = NOW()
RETURNING *;
