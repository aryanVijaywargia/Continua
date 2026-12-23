-- name: ListSessionRows :many
-- Every session, because the filters count the values of all of them. The title is the one
-- that the agent or the user gave, else the first prompt that no other session has.
SELECT sqlc.embed(sessions),
       main.missing AS main_missing,
       (SELECT count(*) FROM sources WHERE sources.session = sessions.id AND sources.subagent_id <> '') AS subagents,
       project.id AS project_id, project.name AS project_name, project.path AS project_path, project.temporary AS project_temporary,
       repositories.name AS folder_name, repositories.path AS folder_path, repositories.temporary AS folder_temporary,
       machines.name AS machine_name,
       CAST(coalesce(title.text, (
           SELECT substr(texts.text, 1, 2000) FROM requests
           JOIN messages ON messages.id = requests.message
           JOIN texts ON texts.source = requests.source AND texts.role = 'prompt' AND texts.n = requests.number
           WHERE requests.source = main.id
           ORDER BY messages.counted_in IS NOT NULL, requests.number LIMIT 1), '') AS TEXT) AS title,
       branch.text AS branch
FROM sessions
LEFT JOIN sources AS main ON main.session = sessions.id AND main.subagent_id = ''
LEFT JOIN repositories ON repositories.id = sessions.repository
LEFT JOIN repositories AS project ON project.id = repositories.project
LEFT JOIN machines ON machines.id = sessions.machine
LEFT JOIN texts AS title ON title.source = main.id AND title.role = 'title' AND title.n = 0
LEFT JOIN texts AS branch ON branch.source = main.id AND branch.role = 'branch' AND branch.n = 0
WHERE sessions.last_activity_at IS NOT NULL
ORDER BY sessions.last_activity_at DESC, sessions.public_id;

-- name: ListActiveSessions :many
-- Which of these sessions have a step that started from one time on and before another one. The
-- slice is the last argument: sqlc numbers the others, and the slice takes more numbers.
SELECT DISTINCT sources.session FROM sources
WHERE EXISTS (
    SELECT 1 FROM steps JOIN messages ON messages.id = steps.message
    WHERE steps.source = sources.id AND messages.counted_in IS NULL
      AND steps.started_at >= CAST(sqlc.arg(since) AS INTEGER) AND steps.started_at < CAST(sqlc.arg(before) AS INTEGER))
  AND sources.session IN (sqlc.slice(sessions));

-- name: ListModels :many
SELECT DISTINCT sources.session, steps.name FROM sources
JOIN steps ON steps.source = sources.id
WHERE sources.session IN (sqlc.slice(sessions)) AND steps.kind = 'LLM'
ORDER BY sources.session, sources.subagent_id <> '', steps.name;

-- name: ListNotableSteps :many
-- The steps that a fact or a problem of these sessions can be made of. Of a step that several
-- files of one session have, only the one that counts.
SELECT sources.session, sources.subagent_id, step_details.source, step_details.seq, step_details.request,
       step_details.kind, step_details.is_command, step_details.started_at, step_details.ended_at,
       step_details.problem, step_details.title, step_details.counted_in, step_details.check_tool, said_passed.shown
FROM sources
JOIN step_details ON step_details.source = sources.id
LEFT JOIN said_passed ON said_passed.source = step_details.source AND said_passed.seq = step_details.seq
LEFT JOIN sources AS owner ON owner.id = step_details.counted_in
WHERE sources.session IN (sqlc.slice(sessions))
  AND (owner.id IS NULL OR owner.session <> sources.session)
  AND (step_details.problem <> '' OR step_details.kind = 'COMPACTION'
       OR (sources.session, step_details.source, step_details.seq) IN (SELECT id, said_wrongly_source, said_wrongly_seq FROM sessions WHERE said_wrongly > 0))
ORDER BY step_details.started_at, step_details.source, step_details.seq;

-- name: ListRequests :many
SELECT requests.number, requests.typed, requests.started_at, requests.ended_at, requests.first_seq, messages.counted_in,
       texts.text AS prompt, texts.original_bytes AS prompt_bytes
FROM requests
JOIN messages ON messages.id = requests.message
LEFT JOIN texts ON texts.source = requests.source AND texts.role = 'prompt' AND texts.n = requests.number
WHERE requests.source = ?
ORDER BY requests.number;

-- name: ListSubagentRows :many
SELECT sources.id, sources.subagent_id, sources.subagent_name, texts.text AS task,
       CAST(coalesce((SELECT steps.name FROM steps WHERE steps.source = sources.id AND steps.kind = 'LLM' AND steps.name <> '<synthetic>' ORDER BY steps.seq LIMIT 1), '') AS TEXT) AS model
FROM sources
LEFT JOIN texts ON texts.source = sources.id AND texts.role = 'task' AND texts.n = 0
WHERE sources.session = ? AND sources.subagent_id <> ''
ORDER BY sources.id;

-- name: ListSubagentStarts :many
-- The step that started each subagent. In old versions only the result of the call names the
-- subagent. A subagent that starts with a copy of its parent has the step too, and did not
-- start itself or another one with it. The two ways to find the step are two queries, because
-- one with OR reads every step of the session for each subagent. CROSS JOIN keeps the order
-- of the tables.
SELECT sources.id, steps.source AS parent_source, steps.seq AS parent_seq, steps.request AS parent_request
FROM sources
CROSS JOIN steps ON steps.source_id = sources.started_by
JOIN sources AS parent ON parent.id = steps.source AND parent.session = sources.session AND parent.id <> sources.id
JOIN messages ON messages.id = steps.message
LEFT JOIN sources AS owner ON owner.id = messages.counted_in
WHERE sources.session = sqlc.arg(session) AND sources.subagent_id <> ''
  AND (owner.id IS NULL OR owner.session <> sources.session)
UNION ALL
SELECT sources.id, steps.source, steps.seq, steps.request
FROM sources AS parent
CROSS JOIN steps ON steps.source = parent.id AND steps.started_subagent IS NOT NULL
JOIN sources ON sources.session = parent.session AND sources.subagent_id = steps.started_subagent
    AND sources.subagent_id <> '' AND sources.started_by IS NULL AND sources.id <> parent.id
JOIN messages ON messages.id = steps.message
LEFT JOIN sources AS owner ON owner.id = messages.counted_in
WHERE parent.session = sqlc.arg(session)
  AND (owner.id IS NULL OR owner.session <> sources.session);

-- name: SumSteps :many
-- The steps of each request and of each subagent, with those that are copies from another
-- session. A step that several files of this session have counts in one of them.
SELECT steps.source, steps.request, count(*) AS steps,
       CAST(min(steps.started_at) AS INTEGER) AS first_at,
       CAST(max(max(steps.started_at, coalesce(steps.ended_at, 0))) AS INTEGER) AS last_at,
       CAST(sum(steps.input_tokens) AS INTEGER) AS input_tokens,
       CAST(sum(steps.cache_write_tokens) AS INTEGER) AS cache_write_tokens,
       CAST(sum(steps.cache_read_tokens) AS INTEGER) AS cache_read_tokens,
       CAST(sum(steps.output_tokens) AS INTEGER) AS output_tokens
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
LEFT JOIN sources AS owner ON owner.id = messages.counted_in
WHERE sources.session = ? AND (owner.id IS NULL OR owner.session <> sources.session)
GROUP BY steps.source, steps.request;

-- name: GetSourceID :one
SELECT sources.id, sessions.last_activity_at FROM sources
JOIN sessions ON sessions.id = sources.session
WHERE sessions.public_id = sqlc.arg(session) AND sources.subagent_id = sqlc.arg(subagent);

-- name: ListVersions :many
SELECT DISTINCT sources.session, source_versions.version
FROM source_versions
JOIN sources ON sources.id = source_versions.source
WHERE sources.session IN (sqlc.slice(sessions));

-- name: ListSteps :many
SELECT sqlc.embed(step_details),
       (SELECT steps.cost_nanos FROM steps WHERE steps.source = step_details.source AND steps.seq = step_details.seq) AS cost_nanos,
       owner_session.public_id AS owner,
       CAST(coalesce((SELECT started.subagent_id FROM sources AS started
        WHERE started.session = sources.session AND started.id <> sources.id AND started.started_by = step_details.source_id
        ORDER BY started.id LIMIT 1), '') AS TEXT) AS starts,
       CAST(EXISTS (SELECT 1 FROM texts WHERE texts.source = step_details.source AND texts.role = 'input' AND texts.n = step_details.seq) AS INTEGER) AS has_input,
       CAST(EXISTS (SELECT 1 FROM texts WHERE texts.source = step_details.source AND texts.role = 'output' AND texts.n = step_details.seq) AS INTEGER) AS has_output
FROM step_details
JOIN sources ON sources.id = step_details.source
LEFT JOIN sources AS owner ON owner.id = step_details.counted_in
LEFT JOIN sessions AS owner_session ON owner_session.id = owner.session
WHERE step_details.source = sqlc.arg(source) AND step_details.seq > sqlc.arg(after)
  AND step_details.request = coalesce(sqlc.narg(request), step_details.request)
  AND step_details.problem = coalesce(sqlc.narg(problem), step_details.problem)
ORDER BY step_details.seq
LIMIT sqlc.arg(max_rows);

-- name: CountSteps :one
SELECT count(*) FROM step_details
WHERE step_details.source = sqlc.arg(source)
  AND step_details.request = coalesce(sqlc.narg(request), step_details.request)
  AND step_details.problem = coalesce(sqlc.narg(problem), step_details.problem);

-- name: StepExists :one
SELECT EXISTS (SELECT 1 FROM steps WHERE source = ? AND seq = ?);

-- name: RequestExists :one
SELECT EXISTS (SELECT 1 FROM requests WHERE source = ? AND number = ?);

-- name: ListListed :many
-- described is -1 when no history of the session says how the agent saw it.
SELECT sources.session, listed_extensions.kind, listed_extensions.name,
       CAST(coalesce(max(listed_extensions.described), -1) AS INTEGER) AS described
FROM listed_extensions
JOIN sources ON sources.id = listed_extensions.source
GROUP BY sources.session, listed_extensions.kind, listed_extensions.name;

-- name: ListModelOutput :many
-- What each model wrote in each session, to say which one did most of the work.
SELECT session, model, CAST(sum(output_tokens) AS INTEGER) AS output_tokens FROM activity
WHERE model <> '' GROUP BY session, model;

-- name: ListSkillOpenings :many
-- An answer has a skill when the user started it, and a call when the model opened it.
SELECT sources.session, steps.skill, steps.kind, steps.started_at FROM steps
JOIN sources ON sources.id = steps.source
JOIN messages ON messages.id = steps.message
WHERE messages.counted_in IS NULL AND steps.skill IS NOT NULL;

-- name: ListSkillsInSessions :many
-- The skills whose text a session has, also when it has it from the session that it goes on from.
SELECT sources.session, CAST(steps.skill AS TEXT) AS name FROM steps
JOIN sources ON sources.id = steps.source
WHERE steps.skill IS NOT NULL
UNION
SELECT sources.session, listed_extensions.name FROM listed_extensions
JOIN sources ON sources.id = listed_extensions.source
WHERE listed_extensions.kind = 'skill' AND listed_extensions.invoked_at IS NOT NULL;

-- name: ListCommandsAfterSkills :many
-- The shell commands of the same request, soon after a skill was opened.
SELECT sources.session, sources.subagent_id, opened.skill, ran.source, ran.seq, ran.request, ran.started_at, ran.mark,
       commands.error_class, CAST(commands.command AS TEXT) AS command
FROM steps AS opened
JOIN sources ON sources.id = opened.source
JOIN messages ON messages.id = opened.message
JOIN steps AS ran ON ran.source = opened.source AND ran.seq > opened.seq AND ran.seq <= opened.seq + 40 AND ran.request = opened.request
JOIN commands ON commands.source = ran.source AND commands.seq = ran.seq
WHERE messages.counted_in IS NULL AND opened.skill IS NOT NULL AND ran.mark IN ('ok', 'error') AND commands.command IS NOT NULL;

-- name: ListExtensionUses :many
-- The calls of skills and MCP servers, with the model of the answer that made them. That is a few
-- steps before the call, or the step itself when the user typed the skill, and a session can have
-- thousands of steps before it. Quarters are as in activity.
SELECT sources.session, steps.name, steps.skill, CAST(steps.started_at / 900000000 AS INTEGER) AS quarter, count(*) AS uses,
       count(CASE WHEN steps.mark = 'error' THEN 1 END) AS failed,
       CAST(max(steps.started_at) AS INTEGER) AS last_at,
       CAST(coalesce((
           SELECT answer.name FROM steps AS answer
           WHERE answer.source = steps.source AND answer.seq <= steps.seq AND answer.message = steps.message AND answer.kind = 'LLM'
           ORDER BY answer.seq DESC LIMIT 1), '') AS TEXT) AS model
FROM steps
JOIN sources ON sources.id = steps.source
JOIN messages ON messages.id = steps.message
WHERE messages.counted_in IS NULL AND (steps.skill IS NOT NULL OR substr(steps.name, 1, 5) = 'mcp__')
  AND steps.started_at >= CAST(sqlc.arg(since) AS INTEGER) AND steps.started_at < CAST(sqlc.arg(before) AS INTEGER)
GROUP BY sources.session, steps.name, steps.skill, quarter, model;

-- name: ListInvokedSkills :many
-- The skills that a session had in use, and that no step of it started, not even an inherited
-- one. A session that goes on from another one has the same skills in use, and that is no
-- second use. NOT IN reads the few steps with a skill once, and NOT EXISTS would for each skill.
SELECT sources.session, listed_extensions.name, CAST(max(listed_extensions.invoked_at) AS INTEGER) AS last_at
FROM listed_extensions
JOIN sources ON sources.id = listed_extensions.source
WHERE listed_extensions.kind = 'skill' AND listed_extensions.invoked_at IS NOT NULL
  AND (sources.session, listed_extensions.name) NOT IN (
      SELECT other.session, steps.skill FROM steps JOIN sources AS other ON other.id = steps.source
      WHERE steps.skill IS NOT NULL)
  AND NOT EXISTS (
      SELECT 1 FROM sessions
      JOIN sources AS before ON before.session = sessions.continued_from
      JOIN listed_extensions AS had ON had.source = before.id
      WHERE sessions.id = sources.session AND had.kind = 'skill' AND had.name = listed_extensions.name AND had.invoked_at IS NOT NULL)
GROUP BY sources.session, listed_extensions.name;

-- name: SumRecords :many
SELECT sessions.agent, count(*) AS files,
       CAST(sum(sources.records) AS INTEGER) AS records,
       CAST(sum(sources.known_records) AS INTEGER) AS known_records,
       CAST(sum(sources.skipped_lines) AS INTEGER) AS skipped_lines
FROM sources
JOIN sessions ON sessions.id = sources.session
GROUP BY sessions.agent
ORDER BY sessions.agent;

-- name: SumUnknowns :many
-- One row for each version, because SQL compares versions as texts.
SELECT sessions.agent, unknowns.level, unknowns.name,
       CAST(sum(unknowns.count) AS INTEGER) AS total,
       unknowns.first_version
FROM unknowns
JOIN sources ON sources.id = unknowns.source
JOIN sessions ON sessions.id = sources.session
GROUP BY sessions.agent, unknowns.level, unknowns.name, unknowns.first_version;

-- name: CountVersions :many
SELECT sessions.agent, source_versions.version, count(DISTINCT sessions.id) AS sessions
FROM source_versions
JOIN sources ON sources.id = source_versions.source
JOIN sessions ON sessions.id = sources.session
GROUP BY sessions.agent, source_versions.version
ORDER BY sessions DESC;

-- name: CountSessions :one
SELECT count(*) FROM sessions;

-- name: SearchSessions :many
-- The sessions with a prompt, an answer, an input or an output that contains the text, with the
-- number of these texts and the best one: a prompt, else an answer, else the first one. SQLite
-- takes the columns without an aggregate from the row of min(). An inherited text counts in the
-- session that owns it. The arguments are in lower case. An input is mostly JSON, which has a
-- quote or a line end only in its escaped form; escaped is NULL when that is equal. CROSS JOIN reads the texts first, and looks up the rest
-- only for those that match.
SELECT sources.session, count(*) AS total, texts.source, texts.role, texts.n,
       coalesce(steps.name, '') AS name, coalesce(steps.kind, '') AS kind, sources.subagent_id,
       CAST(min(texts.at + CASE
           WHEN texts.role = 'prompt' THEN 0
           WHEN steps.kind = 'LLM' THEN 10000000000000000
           ELSE 20000000000000000 END) AS INTEGER) AS best
FROM texts
CROSS JOIN sources ON sources.id = texts.source
LEFT JOIN requests ON texts.role = 'prompt' AND requests.source = texts.source AND requests.number = texts.n
LEFT JOIN steps ON texts.role <> 'prompt' AND steps.source = texts.source AND steps.seq = texts.n
JOIN messages ON messages.id = coalesce(requests.message, steps.message)
WHERE texts.role IN ('prompt', 'input', 'output')
  AND (instr(lower(texts.text), sqlc.arg(plain)) > 0
       OR (texts.role = 'input' AND instr(lower(texts.text), CAST(sqlc.narg(escaped) AS TEXT)) > 0))
  AND (texts.role <> 'prompt' OR sources.subagent_id = '')
  AND messages.counted_in IS NULL
GROUP BY sources.session;

-- name: SearchSession :many
-- The texts of one session that contain the text, as in SearchSessions.
SELECT texts.source, texts.role, texts.n,
       coalesce(steps.name, '') AS name, coalesce(steps.kind, '') AS kind, sources.subagent_id
FROM sources
CROSS JOIN texts ON texts.source = sources.id
LEFT JOIN requests ON texts.role = 'prompt' AND requests.source = texts.source AND requests.number = texts.n
LEFT JOIN steps ON texts.role <> 'prompt' AND steps.source = texts.source AND steps.seq = texts.n
JOIN messages ON messages.id = coalesce(requests.message, steps.message)
WHERE sources.session = sqlc.arg(session)
  AND texts.role IN ('prompt', 'input', 'output')
  AND (instr(lower(texts.text), sqlc.arg(plain)) > 0
       OR (texts.role = 'input' AND instr(lower(texts.text), CAST(sqlc.narg(escaped) AS TEXT)) > 0))
  AND (texts.role <> 'prompt' OR sources.subagent_id = '')
  AND messages.counted_in IS NULL
ORDER BY texts.at, texts.source, texts.n, texts.role;

-- name: ListTypedCommands :many
-- The first word of each prompt that starts like a command. The history says only there that the user
-- typed one that is no skill. CROSS JOIN keeps the order, so that only the prompts are read.
SELECT DISTINCT CAST(substr(texts.text, 2, instr(texts.text || ' ', ' ') - 2) AS TEXT) AS command
FROM sources CROSS JOIN texts ON texts.source = sources.id AND texts.role = 'prompt'
WHERE texts.text LIKE '/%';

-- name: HasHiddenPrompt :one
SELECT EXISTS (
    SELECT 1 FROM sources CROSS JOIN texts ON texts.source = sources.id AND texts.role = 'prompt'
    WHERE texts.text IS NULL AND texts.at >= sqlc.arg(since));

-- name: ListReadServers :many
-- The servers of which a session read a resource. The name of that tool does not have the server, only
-- its input. It is empty when the input is gone.
SELECT DISTINCT
    CAST(coalesce(iif(json_valid(texts.text), json_extract(texts.text, '$.server'), ''), '') AS TEXT) AS server
FROM steps
LEFT JOIN texts ON texts.source = steps.source AND texts.role = 'input' AND texts.n = steps.seq
WHERE steps.name = 'ReadMcpResourceTool';
