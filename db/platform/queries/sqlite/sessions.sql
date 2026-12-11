-- name: GetSession :one
SELECT * FROM sessions WHERE id = ?;

-- name: GetSessionWithTraceCount :one
SELECT sqlc.embed(s),
    (SELECT COUNT(*) FROM traces t WHERE t.session_id = s.id AND t.project_id = s.project_id) AS trace_count
FROM sessions s
WHERE s.id = sqlc.arg(id)
  AND s.project_id = sqlc.arg(project_id);

-- name: ListSessionsWithTraceCount :many
SELECT sqlc.embed(s),
    (SELECT COUNT(*) FROM traces t WHERE t.session_id = s.id AND t.project_id = s.project_id) AS trace_count
FROM sessions s
WHERE s.project_id = sqlc.arg(project_id)
ORDER BY s.created_at DESC, s.id DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountSessions :one
SELECT COUNT(*) FROM sessions WHERE project_id = ?;

-- name: UpdateSession :one
UPDATE sessions
SET name = sqlc.arg(name), metadata = sqlc.arg(metadata), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: UpsertSessionContext :one
-- Materialize session context by (project_id, external_id) with first-non-empty-wins
-- conflict semantics: a stored non-empty name or user_id is never replaced, an empty one
-- is filled, and metadata merges with the stored keys winning. A stored user_name that
-- is empty, null or absent does not win, so a real name arriving later fills it.
--
-- The merge gives what Postgres `excluded.metadata || stored` gives (../sessions.sql), a
-- shallow merge; json_patch would drop keys whose value is null and merge nested
-- objects. It takes each key of the two objects once, the stored one first, and copies
-- the value with ->, which keeps its JSON text (json_each's value column turns true into
-- 1 and rounds a large integer). The store writes only JSON objects. The CAST makes
-- metadata a string, not a *string, in Go.
INSERT INTO sessions (id, project_id, external_id, name, user_id, metadata, created_at, updated_at)
VALUES (
    sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(external_id), sqlc.narg(name), sqlc.narg(user_id),
    CAST(sqlc.arg(metadata) AS TEXT), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (project_id, external_id) DO UPDATE
SET name = COALESCE(NULLIF(sessions.name, ''), NULLIF(excluded.name, '')),
    user_id = COALESCE(NULLIF(sessions.user_id, ''), NULLIF(excluded.user_id, '')),
    metadata = (
        SELECT json_group_object(
            merged.key,
            CASE WHEN merged.from_stored
                THEN COALESCE(sessions.metadata, '{}') -> merged.path
                ELSE excluded.metadata -> merged.path
            END
        )
        FROM (
            SELECT keys.key, keys.fullkey AS path, max(keys.from_stored) AS from_stored
            FROM (
                SELECT key, fullkey, 1 AS from_stored FROM json_each(COALESCE(sessions.metadata, '{}'))
                WHERE key <> 'user_name' OR COALESCE(value, '') <> ''
                UNION ALL
                SELECT key, fullkey, 0 AS from_stored FROM json_each(excluded.metadata)
            ) AS keys
            GROUP BY keys.key
        ) AS merged
    ),
    updated_at = excluded.updated_at
RETURNING *;

-- name: GetOrCreateSessionByExternalID :one
-- Upsert a session by (project_id, external_id). Creates if not exists, refreshes
-- updated_at if exists.
INSERT INTO sessions (id, project_id, external_id, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(external_id), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (project_id, external_id) DO UPDATE SET updated_at = excluded.updated_at
RETURNING *;
