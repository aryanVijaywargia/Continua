-- name: GetSource :one
SELECT * FROM sources WHERE file_key = ?;

-- name: GetSessionByMainKey :one
SELECT * FROM sessions WHERE main_key = ?;

-- name: GetSession :one
SELECT * FROM sessions WHERE id = ?;

-- name: BelongsElsewhere :one
-- Whether a subagent was read before the history said which session it belongs to. It is then
-- in a session without a main file, and the right one is there now.
SELECT EXISTS (
    SELECT 1 FROM sources JOIN sessions ON sessions.id = sources.session
    WHERE sources.file_key = sqlc.arg(file_key) AND sessions.main_key <> sqlc.arg(main_key)
      AND NOT EXISTS (SELECT 1 FROM sources AS main WHERE main.session = sessions.id AND main.subagent_id = '')
      AND EXISTS (SELECT 1 FROM sessions AS other WHERE other.main_key = sqlc.arg(main_key)));

-- name: DeleteSource :exec
DELETE FROM sources WHERE id = ?;

-- name: CountSources :one
SELECT count(*) FROM sources WHERE session = ?;

-- name: PublicIDTaken :one
SELECT EXISTS (SELECT 1 FROM sessions WHERE public_id = ?);

-- name: InsertSession :one
INSERT INTO sessions (agent, public_id, main_key, file_name, machine)
VALUES (?, ?, ?, ?, (SELECT machines.id FROM machines WHERE machines.here = 1)) RETURNING *;

-- name: SetFollows :exec
UPDATE sessions SET follows_key = sqlc.arg(follows_key) WHERE id = sqlc.arg(id);

-- name: SetFollowed :exec
-- The new session is the one that these sessions go on from.
UPDATE sessions SET continued_from = sqlc.arg(id)
WHERE follows_key = sqlc.arg(main_key) AND continued_from IS NULL AND sessions.id <> sqlc.arg(id);

-- name: InsertSource :one
-- SQLite would give the highest id again after its row is gone.
INSERT INTO sources (id, session, file_key, subagent_id)
VALUES ((SELECT max(settings.last_source, coalesce((SELECT max(sources.id) FROM sources), 0)) + 1 FROM settings), ?, ?, ?)
RETURNING *;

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

-- name: DescribeSource :exec
UPDATE sources SET repository = ?, agent_version = ? WHERE id = ?;

-- name: DescribeSession :exec
-- The main file has the subagent_id '', which is before all others.
UPDATE sessions
SET repository = (
        SELECT sources.repository FROM sources WHERE sources.session = sessions.id AND sources.repository IS NOT NULL
        ORDER BY sources.subagent_id, sources.file_key LIMIT 1),
    agent_version = (
        SELECT sources.agent_version FROM sources WHERE sources.session = sessions.id AND sources.agent_version IS NOT NULL
        ORDER BY sources.subagent_id, sources.file_key LIMIT 1)
WHERE sessions.id = ?;

-- name: UpsertRepository :exec
INSERT INTO repositories (id, name, path, temporary) VALUES (?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE
SET name = coalesce(excluded.name, repositories.name), path = coalesce(excluded.path, repositories.path),
    temporary = coalesce(excluded.temporary, repositories.temporary);

-- name: ProjectOf :one
SELECT project FROM repositories WHERE id = ?;

-- name: SetProject :exec
UPDATE repositories SET project = sqlc.narg(project) WHERE id = sqlc.arg(id);

-- name: MoveFolders :exec
UPDATE repositories SET project = sqlc.narg(project) WHERE project = sqlc.arg(before);

-- name: ListFolders :many
SELECT * FROM repositories WHERE path IS NOT NULL ORDER BY id;

-- name: ListFilesOfOldFolders :many
-- The files of the folders whose path went away with their old text. The name stays then, and goes only
-- with hide_text.
SELECT sources.file_key, repositories.id AS folder, repositories.project FROM repositories
JOIN sources ON sources.repository = repositories.id
WHERE repositories.path IS NULL AND repositories.name IS NOT NULL AND sources.missing = 0
ORDER BY sources.id;

-- name: ListProjectsWithoutPath :many
-- A worktree can be of one of these.
SELECT id, name FROM repositories
WHERE path IS NULL AND name IS NOT NULL AND project = id AND coalesce(temporary, 0) = 0;

-- name: GetFolder :one
SELECT * FROM repositories WHERE id = ?;

-- name: ListWorktreeCommands :many
-- The commands that made a worktree and did not fail.
SELECT CAST(commands.command AS TEXT) AS command FROM commands
WHERE commands.command LIKE '%worktree add%' AND coalesce(commands.exit_code, 0) = 0
  AND EXISTS (SELECT 1 FROM steps WHERE steps.source = commands.source AND steps.seq = commands.seq AND steps.mark = 'ok')
ORDER BY commands.source, commands.seq;

-- name: ClearSource :exec
UPDATE sources
SET records = 0, known_records = 0, skipped_lines = 0, repository = NULL, agent_version = NULL,
    read_offset = 0, fingerprint = '', reader_state = ''
WHERE id = ?;

-- name: ListFormerFolders :many
-- The folders whose project is another one: what the user said about their findings is still
-- under the id of the folder.
SELECT id, project FROM repositories WHERE project <> id ORDER BY id;

-- name: ClearUnusedRepositories :exec
-- A folder keeps its name and its path while a file or a session is in it, and a project while
-- one of its folders does.
UPDATE repositories SET name = NULL, path = NULL
WHERE NOT EXISTS (
    SELECT 1 FROM repositories AS folder
    WHERE (folder.id = repositories.id OR folder.project = repositories.id)
      AND (EXISTS (SELECT 1 FROM sources WHERE sources.repository = folder.id)
        OR EXISTS (SELECT 1 FROM sessions WHERE sessions.repository = folder.id)));

-- name: DeleteUnusedRepositories :exec
-- The id of a folder stays while its project has a file or a session, for ListFormerFolders.
DELETE FROM repositories
WHERE NOT EXISTS (
    SELECT 1 FROM repositories AS folder
    WHERE (folder.id = repositories.id OR folder.project IN (repositories.id, repositories.project))
      AND (EXISTS (SELECT 1 FROM sources WHERE sources.repository = folder.id)
        OR EXISTS (SELECT 1 FROM sessions WHERE sessions.repository = folder.id)));

-- name: DeleteSourceSteps :exec
DELETE FROM steps WHERE source = ?;

-- name: DeleteSourceRequests :exec
DELETE FROM requests WHERE source = ?;

-- name: DeleteSourceMessages :exec
DELETE FROM messages WHERE source = ?;

-- name: DeleteSourceTexts :exec
DELETE FROM texts WHERE source = ?;

-- name: DeleteSourceWorkElsewhere :exec
DELETE FROM work_elsewhere WHERE source = ?;

-- name: AddWorkElsewhere :exec
INSERT INTO work_elsewhere (source, at) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteSourceCommands :exec
DELETE FROM commands WHERE source = ?;

-- name: DeleteSourceListed :exec
DELETE FROM listed_extensions WHERE source = ?;

-- name: DeleteSourceUnknowns :exec
DELETE FROM unknowns WHERE source = ?;

-- name: DeleteSourceVersions :exec
DELETE FROM source_versions WHERE source = ?;

-- name: UpsertStep :exec
INSERT INTO steps (
    source, seq, request, source_id, kind, name, message, started_at, ended_at, mark, is_command,
    input_tokens, cache_write_tokens, cache_read_tokens, output_tokens, started_subagent, skill,
    cache_write_long_tokens, fast, cost_nanos
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source, seq) DO UPDATE
SET name = excluded.name,
    ended_at = excluded.ended_at,
    mark = excluded.mark,
    is_command = excluded.is_command,
    skill = excluded.skill,
    input_tokens = excluded.input_tokens,
    cache_write_tokens = excluded.cache_write_tokens,
    cache_read_tokens = excluded.cache_read_tokens,
    output_tokens = excluded.output_tokens,
    started_subagent = excluded.started_subagent,
    cache_write_long_tokens = excluded.cache_write_long_tokens,
    fast = excluded.fast,
    cost_nanos = excluded.cost_nanos;

-- name: UpsertCommand :exec
INSERT INTO commands (
    source, seq, command, program, subcommand, normalized, evidence, reads_only, exit_code, error_class,
    check_tool, check_verdict, feeds_pipe, check_version, check_by_main, ran_nothing, main_failed
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source, seq) DO UPDATE
SET evidence = excluded.evidence,
    exit_code = excluded.exit_code,
    error_class = excluded.error_class,
    check_tool = excluded.check_tool,
    check_verdict = excluded.check_verdict,
    feeds_pipe = excluded.feeds_pipe,
    check_version = excluded.check_version,
    check_by_main = excluded.check_by_main,
    ran_nothing = excluded.ran_nothing,
    main_failed = excluded.main_failed;

-- name: AddListed :exec
INSERT INTO listed_extensions (source, kind, name, invoked_at) VALUES (?, ?, ?, ?)
ON CONFLICT DO UPDATE SET invoked_at = coalesce(excluded.invoked_at, invoked_at);

-- name: SetShown :exec
UPDATE listed_extensions SET described = max(coalesce(described, 0), CAST(sqlc.arg(described) AS INTEGER))
WHERE source = sqlc.arg(source) AND kind = 'skill' AND name = sqlc.arg(name);

-- name: NameSkillOfPlugin :exec
-- Gives the steps of a skill the name with that of its plugin. A step can have only the name of
-- the folder of the skill, and that can be a skill of its own.
UPDATE steps SET skill = sqlc.arg(full_name)
WHERE steps.source = sqlc.arg(source) AND steps.skill = sqlc.arg(folder_name) AND NOT EXISTS (
    SELECT 1 FROM listed_extensions
    WHERE listed_extensions.source = steps.source AND listed_extensions.kind = 'skill' AND listed_extensions.name = steps.skill);

-- name: HasListed :one
SELECT EXISTS (SELECT 1 FROM listed_extensions WHERE source = ? AND kind = ? AND name = ?);

-- name: ListSources :many
SELECT sources.id, sources.file_key, sources.missing FROM sources
JOIN sessions ON sessions.id = sources.session
WHERE sessions.agent = ?;

-- name: SetMissing :exec
UPDATE sources SET missing = ? WHERE id = ?;

-- name: HasRequest :one
SELECT EXISTS (SELECT 1 FROM requests WHERE record_id = ? AND source = ?);

-- name: GetStep :one
SELECT steps.*, messages.key AS message_key, commands.command FROM steps
JOIN messages ON messages.id = steps.message
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
WHERE steps.source_id = sqlc.arg(source_id) AND steps.source = sqlc.arg(source);

-- name: UpsertRequest :exec
INSERT INTO requests (source, number, record_id, prompt_id, typed, message, started_at, ended_at, first_seq)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source, number) DO UPDATE
SET record_id = excluded.record_id,
    prompt_id = excluded.prompt_id,
    typed = excluded.typed,
    message = excluded.message,
    started_at = excluded.started_at,
    ended_at = max(excluded.ended_at, requests.ended_at),
    first_seq = excluded.first_seq;

-- name: ExtendRequest :exec
UPDATE requests SET ended_at = max(ended_at, sqlc.arg(ended_at)) WHERE source = sqlc.arg(source) AND number = sqlc.arg(number);

-- name: DeleteRequest :one
DELETE FROM requests WHERE source = ? AND number = ? RETURNING message;

-- name: GetText :one
SELECT * FROM texts WHERE source = ? AND role = ? AND n = ?;

-- name: GetOutput :one
SELECT texts.* FROM texts
JOIN steps ON steps.source = texts.source AND steps.seq = texts.n
WHERE texts.source = sqlc.arg(source) AND texts.role = 'output' AND steps.source_id = sqlc.arg(source_id);

-- name: AddStepTitle :exec
-- The first text of an answer is its title.
INSERT INTO texts (source, role, n, at, state, text, original_bytes, cut, masked)
VALUES (?, 'step_title', ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING;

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
