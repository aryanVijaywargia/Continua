-- name: GetMessage :one
SELECT id FROM messages WHERE key = ? AND source = ?;

-- name: InsertMessage :one
INSERT INTO messages (source, session, key, at) VALUES (?, ?, ?, ?) RETURNING id;

-- name: DeleteMessage :exec
DELETE FROM messages WHERE id = ?;

-- name: InAnotherSource :one
SELECT EXISTS (SELECT 1 FROM messages WHERE key = sqlc.arg(key) AND source <> sqlc.arg(source));

-- name: SharingSessions :many
-- The session and those that have one of its messages too.
SELECT DISTINCT other.session FROM messages AS mine
JOIN messages AS other ON other.key = mine.key
WHERE mine.session = ?;

-- name: SetMessageRange :exec
-- For a session that shares no message.
UPDATE sessions
SET first_unshared_at = (SELECT min(at) FROM messages WHERE messages.session = sessions.id),
    last_message_at = (SELECT max(at) FROM messages WHERE messages.session = sessions.id),
    shares_messages = 0
WHERE sessions.id = ?;

-- name: SetLastMessage :exec
UPDATE sessions
SET last_message_at = (SELECT max(at) FROM messages WHERE messages.session = sessions.id)
WHERE sessions.id = ?;

-- name: SetSharedMessageRange :exec
UPDATE sessions
SET first_unshared_at = (
        SELECT min(mine.at) FROM messages AS mine
        WHERE mine.session = sessions.id AND NOT EXISTS (
            SELECT 1 FROM messages AS other WHERE other.key = mine.key AND other.session <> mine.session)),
    last_message_at = (SELECT max(mine.at) FROM messages AS mine WHERE mine.session = sessions.id),
    shares_messages = EXISTS (
        SELECT 1 FROM messages AS mine JOIN messages AS other ON other.key = mine.key AND other.source <> mine.source
        WHERE mine.session = sessions.id)
WHERE sessions.id = ?;

-- name: ListWrongOwners :many
-- The messages in the files of these sessions, and the copies of them in others, whose
-- owner is another one than the row says. The order says who owns a message: a session whose
-- messages are all in others too, because it is what the others continued; else the one that
-- went on first; else the one that ended first; else the smaller id. In one session the main
-- file goes before its subagents.
SELECT ranked.id, ranked.session, ranked.source, CAST(ranked.owner AS INTEGER) AS owner
FROM (
    SELECT holder.id, holder.session, holder.source, holder.counted_in,
           first_value(holder.source) OVER (
               PARTITION BY holder.key
               ORDER BY sessions.first_unshared_at IS NOT NULL, sessions.first_unshared_at,
                        sessions.last_message_at, sessions.file_name, sessions.main_key,
                        sources.subagent_id, sources.file_key) AS owner
    FROM messages AS holder
    JOIN sessions ON sessions.id = holder.session
    JOIN sources ON sources.id = holder.source
    WHERE holder.key IN (SELECT mine.key FROM messages AS mine WHERE mine.session IN (sqlc.slice(sessions)))
) AS ranked
WHERE ranked.owner <> coalesce(ranked.counted_in, ranked.source);

-- name: SetOwner :exec
UPDATE messages SET counted_in = sqlc.narg(owner) WHERE id = sqlc.arg(id);

-- name: SameFirstMessage :one
-- Whether another session went on at the same moment, so that its last message decides.
SELECT EXISTS (
    SELECT 1 FROM sessions AS other JOIN sessions AS mine ON mine.first_unshared_at = other.first_unshared_at
    WHERE mine.id = ? AND other.id <> mine.id AND other.shares_messages = 1);

-- name: StepTotals :one
-- The steps of a session and its subagents that count in it. A time of 0 stands for none.
SELECT count(*) AS steps,
       CAST(coalesce(min(steps.started_at), 0) AS INTEGER) AS first_at,
       CAST(coalesce(max(max(steps.started_at, coalesce(steps.ended_at, 0))), 0) AS INTEGER) AS last_at,
       CAST(coalesce(sum(steps.input_tokens), 0) AS INTEGER) AS input_tokens,
       CAST(coalesce(sum(steps.cache_write_tokens), 0) AS INTEGER) AS cache_write_tokens,
       CAST(coalesce(sum(steps.cache_read_tokens), 0) AS INTEGER) AS cache_read_tokens,
       CAST(coalesce(sum(steps.output_tokens), 0) AS INTEGER) AS output_tokens,
       CAST(coalesce(sum(CASE WHEN sources.subagent_id <> '' THEN steps.output_tokens END), 0) AS INTEGER) AS subagent_output_tokens,
       CAST(total(steps.cost_nanos) AS INTEGER) AS cost_nanos,
       CAST(coalesce(sum(steps.cost_nanos IS NULL AND (steps.input_tokens <> 0 OR steps.cache_write_tokens <> 0
           OR steps.cache_read_tokens <> 0 OR steps.output_tokens <> 0)), 0) AS INTEGER) AS unpriced_answers,
       CAST(coalesce(sum(steps.kind = 'COMPACTION'), 0) AS INTEGER) AS compactions,
       CAST(coalesce(sum(steps.mark IN ('denied', 'hook_blocked')), 0) AS INTEGER) AS blocked_calls
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND messages.counted_in IS NULL;

-- name: LongestCommand :one
-- -1 stands for a session without a command that returned.
SELECT CAST(coalesce(max(steps.ended_at - steps.started_at), -1) AS INTEGER) AS length_us
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND messages.counted_in IS NULL AND steps.is_command = 1;

-- name: CountUnmarkedFailures :one
SELECT count(*) FROM sources
JOIN commands ON commands.source = sources.id
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND messages.counted_in IS NULL AND commands.check_verdict = 'failed' AND steps.mark = 'ok';

-- name: LastCheck :one
-- was_known is 1 when the session has this check as its failed one already.
SELECT steps.source, steps.seq, steps.started_at, commands.check_verdict, commands.program, commands.subcommand,
       CAST(coalesce(sessions.failed_check_source = steps.source AND sessions.failed_check_seq = steps.seq, 0) AS INTEGER) AS was_known
FROM sources
JOIN sessions ON sessions.id = sources.session
JOIN commands ON commands.source = sources.id
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND messages.counted_in IS NULL AND commands.check_tool IS NOT NULL
ORDER BY steps.started_at DESC, steps.source DESC, steps.seq DESC
LIMIT 1;

-- name: RanWithoutResult :one
-- Whether the command ran since then with no known result, so that nobody knows how it ended.
-- One without its text can be any command.
SELECT CAST(EXISTS (
    SELECT 1 FROM sources
    JOIN steps ON steps.source = sources.id
    JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
    WHERE sources.session = sqlc.arg(session) AND steps.mark IN ('no_result', 'interrupted') AND steps.started_at >= sqlc.arg(since)
      AND (commands.program IS NULL OR CAST(sqlc.arg(program) AS TEXT) = ''
           OR commands.program = CAST(sqlc.arg(program) AS TEXT) AND coalesce(commands.subcommand, '') = CAST(sqlc.arg(subcommand) AS TEXT))
) AS INTEGER) AS found;

-- name: ListFailedOften :many
-- The commands that failed at least this often in one request.
SELECT steps.source, steps.request, CAST(commands.command AS TEXT) AS command
FROM sources
JOIN commands ON commands.source = sources.id
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
WHERE sources.session = sqlc.arg(session) AND messages.counted_in IS NULL AND steps.mark = 'error' AND commands.command IS NOT NULL
GROUP BY steps.source, steps.request, commands.command
HAVING count(*) >= CAST(sqlc.arg(times) AS INTEGER)
ORDER BY min(steps.started_at), steps.source, steps.request, min(steps.seq);

-- name: ListRunsOfCommand :many
SELECT steps.seq, steps.started_at, steps.mark
FROM steps
JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
JOIN messages ON messages.id = steps.message
WHERE steps.source = ? AND steps.request = ? AND commands.command = ? AND messages.counted_in IS NULL
ORDER BY steps.seq;

-- name: ListChanges :many
-- The calls of a session that ran and can have changed a file. A command that failed can have
-- done so before. internal/coding takes out the tools that change none.
SELECT steps.name, steps.started_at, CAST(coalesce(steps.ended_at, steps.started_at) AS INTEGER) AS ended_at, commands.command
FROM sources
JOIN steps ON steps.source = sources.id
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
WHERE sources.session = ? AND steps.kind = 'TOOL' AND coalesce(steps.mark, '') NOT IN ('denied', 'hook_blocked')
  AND CASE WHEN steps.is_command = 1 THEN coalesce(commands.reads_only, 0) = 0 ELSE coalesce(steps.mark, '') <> 'error' END;

-- name: FailedAgainWithoutText :one
-- What was known about the session before the text of its commands was deleted.
SELECT sessions.failed_again, commands.source, commands.seq
FROM sessions
JOIN sources ON sources.session = sessions.id
JOIN commands ON commands.source = sources.id
JOIN steps ON steps.source = commands.source AND steps.seq = commands.seq
JOIN messages ON messages.id = steps.message
WHERE sessions.id = ? AND commands.source = sessions.failed_again_source AND commands.seq = sessions.failed_again_seq
  AND commands.command IS NULL AND messages.counted_in IS NULL;

-- name: RequestTotals :one
-- The prompts of the main file that count in the session.
SELECT count(*) AS requests,
       CAST(coalesce(min(requests.started_at), 0) AS INTEGER) AS first_at,
       CAST(coalesce(max(requests.ended_at), 0) AS INTEGER) AS last_at
FROM sources
JOIN requests ON requests.source = sources.id
JOIN messages ON messages.id = requests.message
WHERE sources.session = ? AND sources.subagent_id = '' AND messages.counted_in IS NULL;

-- name: ListSessionRequestTimes :many
-- As ListRequestSpans, for one session and with the inherited requests.
SELECT requests.number, requests.started_at, requests.ended_at, messages.counted_in IS NOT NULL AS inherited
FROM sources
JOIN requests ON requests.source = sources.id
JOIN messages ON messages.id = requests.message
WHERE sources.session = ? AND sources.subagent_id = ''
ORDER BY requests.started_at;

-- name: ListSessionStepTimes :many
-- As SumActivity, for one session and with the inherited steps.
SELECT messages.counted_in IS NOT NULL AS inherited, CAST(min(steps.started_at) AS INTEGER) AS started_at,
       CAST(max(min(steps.started_at + CAST(sqlc.arg(longest_us) AS INTEGER),
           CASE WHEN steps.mark IN ('denied', 'hook_blocked') OR steps.name IN ('AskUserQuestion', 'ExitPlanMode', 'request_user_input')
                THEN steps.started_at ELSE coalesce(steps.ended_at, steps.started_at) END)) AS INTEGER) AS ended_at
FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sources.session = sqlc.arg(session)
GROUP BY inherited, steps.started_at / 60000000
ORDER BY started_at;

-- name: ContinuedFrom :one
SELECT owner.session FROM messages
JOIN sources ON sources.id = messages.source
JOIN sources AS owner ON owner.id = messages.counted_in
WHERE messages.session = ? AND sources.subagent_id = '' AND owner.session <> messages.session
ORDER BY messages.at DESC, messages.key DESC
LIMIT 1;

-- name: Follows :one
-- The session that the history of this one names as the earlier one.
SELECT earlier.id FROM sessions AS later
JOIN sessions AS earlier ON earlier.main_key = later.follows_key
WHERE later.id = ? AND earlier.id <> later.id;

-- name: CountInheritedSteps :one
SELECT count(*) FROM sources
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
JOIN sources AS owner ON owner.id = messages.counted_in
WHERE sources.session = ? AND sources.subagent_id = '' AND owner.session <> sources.session;

-- name: SetTotals :exec
-- A session that inherited everything has the times of its messages, so it still has a place
-- in the list.
UPDATE sessions
SET started_at = coalesce(sqlc.narg(started_at), (SELECT min(at) FROM messages WHERE messages.session = sessions.id)),
    last_activity_at = coalesce(sqlc.narg(last_activity_at), sessions.last_message_at),
    length_us = sqlc.arg(length_us),
    longest_command_us = sqlc.narg(longest_command_us),
    input_tokens = sqlc.arg(input_tokens),
    cache_write_tokens = sqlc.arg(cache_write_tokens),
    cache_read_tokens = sqlc.arg(cache_read_tokens),
    output_tokens = sqlc.arg(output_tokens),
    request_count = sqlc.arg(request_count),
    step_count = sqlc.arg(step_count),
    unmarked_failures = sqlc.arg(unmarked_failures),
    blocked_calls = sqlc.arg(blocked_calls),
    compactions = sqlc.arg(compactions),
    subagent_output_tokens = sqlc.arg(subagent_output_tokens),
    cost_nanos = sqlc.arg(cost_nanos),
    unpriced_answers = sqlc.arg(unpriced_answers),
    failed_check_source = sqlc.narg(failed_check_source),
    failed_check_seq = sqlc.narg(failed_check_seq),
    failed_again = sqlc.arg(failed_again),
    failed_again_source = sqlc.narg(failed_again_source),
    failed_again_seq = sqlc.narg(failed_again_seq),
    said_wrongly = sqlc.arg(said_wrongly),
    said_wrongly_source = sqlc.narg(said_wrongly_source),
    said_wrongly_seq = sqlc.narg(said_wrongly_seq),
    main_nanos = sqlc.arg(main_nanos),
    setup_nanos = sqlc.arg(setup_nanos),
    lost_nanos = sqlc.arg(lost_nanos),
    long_nanos = sqlc.arg(long_nanos),
    setup_tokens = sqlc.arg(setup_tokens),
    lost_times = sqlc.arg(lost_times),
    lost_by_pause = sqlc.arg(lost_by_pause),
    lost_by_model = sqlc.arg(lost_by_model),
    long_source = sqlc.narg(long_source),
    long_seq = sqlc.narg(long_seq),
    lost_source = sqlc.narg(lost_source),
    lost_seq = sqlc.narg(lost_seq),
    continued_from = sqlc.narg(continued_from),
    inherited_steps = sqlc.arg(inherited_steps)
WHERE sessions.id = sqlc.arg(id);

-- name: ListLastCompactions :many
-- When the sessions with at least so many compactions filled their context the last time.
SELECT sources.session, CAST(max(steps.started_at) AS INTEGER) AS at
FROM sessions
JOIN sources ON sources.session = sessions.id
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sessions.compactions >= CAST(sqlc.arg(times) AS INTEGER) AND steps.kind = 'COMPACTION' AND messages.counted_in IS NULL
GROUP BY sources.session;

-- name: ListAnswersOfSession :many
-- The answers and the compactions of a session and its subagents, also inherited ones, in the order
-- of each file.
SELECT steps.source, steps.seq, steps.request, steps.name, steps.started_at, CAST(coalesce(steps.ended_at, steps.started_at) AS INTEGER) AS ended_at,
       CAST(steps.kind = 'COMPACTION' AS INTEGER) AS is_compaction, CAST(sources.subagent_id = '' AS INTEGER) AS is_main,
       CAST(messages.counted_in IS NOT NULL AS INTEGER) AS is_inherited, CAST(sessions.follows_key IS NOT NULL AS INTEGER) AS goes_on,
       steps.input_tokens, steps.cache_write_tokens, steps.cache_write_long_tokens, steps.cache_read_tokens, steps.output_tokens, steps.fast,
       steps.cost_nanos, steps.setup_tokens, steps.history_tokens, steps.lost_tokens,
       steps.setup_nanos, steps.history_nanos, steps.lost_nanos, steps.output_nanos
FROM sources
JOIN sessions ON sessions.id = sources.session
JOIN steps ON steps.source = sources.id
JOIN messages ON messages.id = steps.message
WHERE sources.session = ? AND steps.kind <> 'TOOL'
ORDER BY steps.source, steps.seq;

-- name: PromptBytes :one
-- How long the prompts up to one request were, before anything was cut.
SELECT CAST(coalesce(sum(original_bytes), 0) AS INTEGER) FROM texts
WHERE source = sqlc.arg(source) AND role = 'prompt' AND n <= sqlc.arg(request);

-- name: SetSpentOn :exec
UPDATE steps
SET setup_tokens = sqlc.arg(setup_tokens), history_tokens = sqlc.arg(history_tokens), lost_tokens = sqlc.arg(lost_tokens),
    setup_nanos = sqlc.arg(setup_nanos), history_nanos = sqlc.arg(history_nanos), lost_nanos = sqlc.arg(lost_nanos),
    output_nanos = sqlc.arg(output_nanos)
WHERE source = sqlc.arg(source) AND seq = sqlc.arg(seq);
