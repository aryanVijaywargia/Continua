-- What a change of the setup is compared by.

-- name: ListAnswersByModel :many
-- How many answers of each model the main agent of each session got.
SELECT sources.session, steps.name, count(*) AS answers
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.kind = 'LLM' AND sources.subagent_id = ''
GROUP BY sources.session, steps.name;

-- name: ListInstructionEdits :many
-- Where an agent changed a file with instructions for agents. Which of these files count is
-- decided in internal/coding/changes.go.
SELECT sources.session, steps.started_at, texts.text AS file
-- The order of the join is fixed, because SQLite would read all texts first.
FROM steps
CROSS JOIN texts ON texts.source = steps.source AND texts.role = 'step_title' AND texts.n = steps.seq
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.name IN ('Edit', 'MultiEdit', 'Write', 'apply_patch', 'edit', 'write', 'multiedit',
    'write_to_file', 'replace_file_content', 'multi_replace_file_content', 'search_replace', 'StrReplace', 'ApplyPatch') AND steps.mark = 'ok'
  AND (texts.text LIKE '%CLAUDE.md' OR texts.text LIKE '%AGENTS.md' OR texts.text LIKE '%GEMINI.md' OR texts.text LIKE '%SKILL.md')
ORDER BY steps.started_at;

-- name: ListUnseenEdits :many
-- The sessions that changed a file whose name is hidden or deleted, with the first and the last time.
SELECT sources.session, CAST(MIN(steps.started_at) AS INTEGER) AS first_at, CAST(MAX(steps.started_at) AS INTEGER) AS last_at
FROM steps
CROSS JOIN texts ON texts.source = steps.source AND texts.role = 'step_title' AND texts.n = steps.seq
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.name IN ('Edit', 'MultiEdit', 'Write', 'apply_patch', 'edit', 'write', 'multiedit',
    'write_to_file', 'replace_file_content', 'multi_replace_file_content', 'search_replace', 'StrReplace', 'ApplyPatch') AND steps.mark = 'ok'
  AND texts.text IS NULL
GROUP BY sources.session;

-- name: ListSessionsWithoutText :many
-- The sessions with a command whose text is hidden or deleted.
SELECT DISTINCT sources.session
FROM commands
JOIN sources ON sources.id = commands.source
WHERE commands.command IS NULL;
