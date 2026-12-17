-- name: CreateAIThread :exec
INSERT INTO ai_threads (id, project_id, scope_kind, scope_id, title, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(scope_kind), sqlc.arg(scope_id), sqlc.arg(title), sqlc.arg(now), sqlc.arg(now));

-- name: GetAIThread :one
SELECT * FROM ai_threads WHERE id = $1 AND project_id = $2;

-- name: ListAIThreads :many
SELECT * FROM ai_threads
WHERE project_id = sqlc.arg(project_id)
  AND (sqlc.arg(scope_kind)::text = '' OR scope_kind = sqlc.arg(scope_kind)::text)
  AND (sqlc.arg(scope_id)::text = '' OR scope_id = sqlc.arg(scope_id)::text)
ORDER BY updated_at DESC, id DESC
LIMIT sqlc.arg(limit_count) OFFSET sqlc.arg(offset_count);

-- name: DeleteAIThread :execrows
DELETE FROM ai_threads WHERE id = $1 AND project_id = $2;

-- name: AddAIThreadSource :exec
INSERT INTO ai_thread_sources (source_id, thread_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: TouchAIThread :exec
UPDATE ai_threads
SET updated_at = sqlc.arg(now), title = CASE WHEN title = '' THEN sqlc.arg(title)::text ELSE title END
WHERE id = sqlc.arg(id);

-- name: CreateAIRun :exec
INSERT INTO ai_runs (id, thread_id, mode, status, provider, model, started_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: UpdateAIRun :execrows
UPDATE ai_runs
SET status = $2, input_tokens = $3, output_tokens = $4, tool_calls = $5, bad_citations = $6,
    egress_bytes = $7, error = $8, finished_at = $9
WHERE id = $1 AND status = 'running';

-- name: GetAIRun :one
SELECT sqlc.embed(r) FROM ai_runs r
JOIN ai_threads t ON t.id = r.thread_id
WHERE r.id = $1 AND t.project_id = $2;

-- name: ListAIRuns :many
SELECT * FROM ai_runs WHERE thread_id = $1 ORDER BY started_at, id;

-- name: InsertAIStep :exec
INSERT INTO ai_steps (run_id, seq, thread_id, kind, tool, args_json, result_json, summary, entity_ids_json, data_json, duration_ms, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- The readers of steps leave out result_json: the tool results of one run can take
-- megabytes, and neither the stream nor a follow-up needs them.

-- name: ListAIStepsAfter :many
SELECT run_id, seq, thread_id, kind, tool, args_json, summary, entity_ids_json, data_json, duration_ms, created_at
FROM ai_steps
WHERE run_id = sqlc.arg(run_id) AND seq > sqlc.arg(after)
ORDER BY seq
LIMIT sqlc.arg(limit_count);

-- name: ListAIThreadSteps :many
SELECT run_id, seq, thread_id, kind, tool, args_json, summary, entity_ids_json, data_json, duration_ms, created_at
FROM ai_steps
WHERE thread_id = $1
ORDER BY run_id, seq;

-- name: GetAIStepResult :one
SELECT s.result_json FROM ai_steps s
JOIN ai_threads t ON t.id = s.thread_id
WHERE s.run_id = sqlc.arg(run_id) AND s.seq = sqlc.arg(seq) AND t.project_id = sqlc.arg(project_id)
  AND s.result_json IS NOT NULL;

-- name: InsertInterruptedAISteps :exec
INSERT INTO ai_steps (run_id, seq, thread_id, kind, data_json, created_at)
SELECT r.id, COALESCE((SELECT MAX(s.seq) FROM ai_steps s WHERE s.run_id = r.id), 0) + 1, r.thread_id, 'finish',
       sqlc.arg(data_json)::text, sqlc.arg(now)::timestamptz
FROM ai_runs r
JOIN ai_threads t ON t.id = r.thread_id
WHERE r.status = 'running' AND t.project_id = sqlc.arg(project_id);

-- name: InterruptAIRuns :exec
UPDATE ai_runs SET status = 'interrupted', finished_at = sqlc.arg(now)::timestamptz
WHERE status = 'running' AND thread_id IN (SELECT id FROM ai_threads WHERE project_id = sqlc.arg(project_id));

-- name: AddAIUsage :exec
INSERT INTO ai_usage_daily (day, provider, model, input_tokens, output_tokens)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (day, provider, model) DO UPDATE
SET input_tokens = ai_usage_daily.input_tokens + EXCLUDED.input_tokens,
    output_tokens = ai_usage_daily.output_tokens + EXCLUDED.output_tokens;

-- name: AITokensOn :one
SELECT COALESCE(SUM(input_tokens + output_tokens), 0)::bigint AS tokens FROM ai_usage_daily WHERE day = $1;
