-- name: ListCommandRuns :many
-- The shell commands of these sessions without inherited ones, in the order in which each agent ran them.
SELECT sources.session, sources.subagent_id, steps.source, steps.seq, steps.request, steps.started_at,
       CAST(coalesce(steps.mark, '') AS TEXT) AS mark,
       commands.command, commands.program, commands.subcommand, commands.normalized, commands.evidence,
       commands.error_class, commands.check_tool, commands.check_verdict, commands.feeds_pipe,
       commands.reads_only, commands.check_version, commands.check_by_main
FROM commands
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = commands.source
WHERE messages.counted_in IS NULL AND sources.session IN (sqlc.slice(sessions))
ORDER BY steps.source, steps.seq;

-- name: ListBlocks :many
-- The calls that were refused, by the user, a rule, a hook or the system.
SELECT sources.session, steps.source, steps.request, steps.seq, steps.started_at
FROM steps
JOIN sources ON sources.id = steps.source
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
WHERE sources.session IN (sqlc.slice(sessions)) AND (steps.mark IN ('denied', 'hook_blocked') OR commands.error_class = 'permission')
ORDER BY steps.source, steps.seq;

-- name: ListCommandsOfRequest :many
-- The commands of the agent for a request, without what came after a refused call: that can be a way around it.
SELECT CAST(commands.command AS TEXT) AS command, CAST(coalesce(steps.mark, '') <> 'ok' AS INTEGER) AS failed
FROM steps
JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
WHERE steps.source = sqlc.arg(source) AND steps.request = sqlc.arg(request) AND commands.command IS NOT NULL
  AND steps.seq < (SELECT coalesce(min(blocked.seq), 9223372036854775807)
      FROM steps AS blocked
      LEFT JOIN commands AS refused ON refused.source = blocked.source AND refused.seq = blocked.seq
      WHERE blocked.source = sqlc.arg(source) AND blocked.request = sqlc.arg(request)
        AND (blocked.mark IN ('denied', 'hook_blocked') OR refused.error_class = 'permission'))
ORDER BY steps.seq LIMIT sqlc.arg(most);

-- name: ListRequestStarts :many
-- When a person typed each prompt of a session.
SELECT sources.session, requests.started_at
FROM requests
JOIN sources ON sources.id = requests.source
WHERE sources.subagent_id = '' AND requests.typed = 1 AND sources.session IN (sqlc.slice(sessions))
ORDER BY sources.session, requests.started_at;

-- name: ListTypedRequests :many
-- The prompts that a person typed, without inherited ones and without those whose text is gone.
SELECT sources.session, requests.source, requests.number, requests.started_at, requests.first_seq,
       CAST(texts.text AS TEXT) AS prompt
FROM requests
JOIN messages ON messages.id = requests.message
JOIN sources ON sources.id = requests.source
JOIN texts ON texts.source = requests.source AND texts.role = 'prompt' AND texts.n = requests.number
WHERE requests.typed = 1 AND messages.counted_in IS NULL AND sources.subagent_id = '' AND texts.state = 'stored'
  AND requests.first_seq IS NOT NULL AND sources.session IN (sqlc.slice(sessions))
ORDER BY requests.started_at;

-- name: ListSkillUses :many
SELECT sources.session, steps.skill, steps.started_at, steps.mark, steps.name FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL AND steps.skill IS NOT NULL AND sources.session IN (sqlc.slice(sessions));

-- name: ListAnswers :many
SELECT * FROM finding_answers;

-- name: SetDecision :exec
INSERT INTO finding_answers (finding, kind, state, reason, skill, decided_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (finding) DO UPDATE
SET state = excluded.state, reason = excluded.reason, skill = excluded.skill, decided_at = excluded.decided_at;

-- name: SetReview :exec
INSERT INTO finding_answers (finding, kind, verdict, review_reason) VALUES (?, ?, ?, ?)
ON CONFLICT (finding) DO UPDATE SET verdict = excluded.verdict, review_reason = excluded.review_reason;

-- name: CopyAnswer :exec
INSERT INTO finding_answers (finding, kind, state, reason, skill, decided_at, verdict, review_reason)
SELECT CAST(sqlc.arg(finding) AS TEXT), kind, state, reason, skill, decided_at, verdict, review_reason
FROM finding_answers AS said WHERE said.finding = sqlc.arg(before);

-- name: MoveAnswer :exec
UPDATE finding_answers SET finding = sqlc.arg(finding) WHERE finding = sqlc.arg(before);
