-- name: GetSource :one
SELECT * FROM sources WHERE file_key = ?;

-- name: GetSessionByMainKey :one
SELECT * FROM sessions WHERE main_key = ?;

-- name: PublicIDTaken :one
SELECT EXISTS (SELECT 1 FROM sessions WHERE public_id = ?);

-- name: InsertSession :one
INSERT INTO sessions (agent, public_id, main_key) VALUES (?, ?, ?) RETURNING *;

-- name: InsertSource :one
INSERT INTO sources (session, file_key, subagent_id) VALUES (?, ?, ?) RETURNING *;

-- name: UpdateSource :exec
UPDATE sources
SET read_offset = sqlc.arg(read_offset),
    fingerprint = sqlc.arg(fingerprint),
    file_size = sqlc.arg(file_size),
    modified_at = sqlc.arg(modified_at),
    reader_version = sqlc.arg(reader_version),
    reader_state = sqlc.arg(reader_state),
    records = records + sqlc.arg(records),
    known_records = known_records + sqlc.arg(known_records),
    skipped_lines = skipped_lines + sqlc.arg(skipped_lines),
    missing = 0
WHERE id = sqlc.arg(id);

-- name: SetSubagent :exec
UPDATE sources SET subagent_name = sqlc.narg(name), started_by = sqlc.narg(started_by) WHERE id = sqlc.arg(id);

-- name: SetRepository :exec
UPDATE sessions SET repository = sqlc.arg(repository) WHERE id = sqlc.arg(id);

-- name: SetAgentVersion :exec
UPDATE sessions SET agent_version = sqlc.arg(version) WHERE id = sqlc.arg(id);

-- name: UpsertRepository :exec
INSERT INTO repositories (id, name, path) VALUES (?, ?, ?)
ON CONFLICT (id) DO UPDATE
SET name = coalesce(excluded.name, repositories.name), path = coalesce(excluded.path, repositories.path);

-- name: ClearSource :exec
UPDATE sources SET records = 0, known_records = 0, skipped_lines = 0 WHERE id = ?;

-- name: DeleteSourceSteps :exec
DELETE FROM steps WHERE source = ?;

-- name: DeleteSourceRequests :exec
DELETE FROM requests WHERE source = ?;

-- name: DeleteSourceMessages :exec
DELETE FROM messages WHERE source = ?;

-- name: DeleteSourceTexts :exec
DELETE FROM texts WHERE source = ?;

-- name: DeleteSourceUnknowns :exec
DELETE FROM unknowns WHERE source = ?;

-- name: DeleteSourceVersions :exec
DELETE FROM source_versions WHERE source = ?;

-- name: UpsertStep :exec
INSERT INTO steps (
    source, seq, request, source_id, kind, name, message, started_at, ended_at, mark, is_command,
    input_tokens, cache_write_tokens, cache_read_tokens, output_tokens, started_subagent
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source, seq) DO UPDATE
SET name = excluded.name,
    ended_at = excluded.ended_at,
    mark = excluded.mark,
    input_tokens = excluded.input_tokens,
    cache_write_tokens = excluded.cache_write_tokens,
    cache_read_tokens = excluded.cache_read_tokens,
    output_tokens = excluded.output_tokens,
    started_subagent = excluded.started_subagent;

-- name: GetStep :one
SELECT steps.*, messages.key AS message_key FROM steps
JOIN messages ON messages.id = steps.message
WHERE steps.source_id = sqlc.arg(source_id) AND steps.source = sqlc.arg(source);

-- name: UpsertRequest :exec
INSERT INTO requests (source, number, record_id, prompt_id, message, started_at, ended_at, first_seq)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source, number) DO UPDATE
SET record_id = excluded.record_id,
    prompt_id = excluded.prompt_id,
    message = excluded.message,
    started_at = excluded.started_at,
    ended_at = excluded.ended_at,
    first_seq = excluded.first_seq;

-- name: DeleteRequest :one
DELETE FROM requests WHERE source = ? AND number = ? RETURNING message;

-- name: GetText :one
SELECT * FROM texts WHERE source = ? AND role = ? AND n = ?;

-- name: UpsertText :exec
INSERT INTO texts (source, role, n, at, state, text, original_bytes, cut, masked)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source, role, n) DO UPDATE
SET at = excluded.at,
    state = excluded.state,
    text = excluded.text,
    original_bytes = excluded.original_bytes,
    cut = excluded.cut,
    masked = excluded.masked;

-- name: DeleteText :exec
DELETE FROM texts WHERE source = ? AND role = ? AND n = ?;

-- name: AddUnknown :exec
INSERT INTO unknowns (source, level, name, count, first_version) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (source, level, name) DO UPDATE SET count = unknowns.count + excluded.count;

-- name: AddVersion :exec
INSERT INTO source_versions (source, version) VALUES (?, ?) ON CONFLICT DO NOTHING;
