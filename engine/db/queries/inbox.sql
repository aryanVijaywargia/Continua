-- name: CreateInboxItem :one
INSERT INTO engine.inbox (
    project_id,
    instance_id,
    run_id,
    history_id,
    kind,
    payload,
    available_at,
    dedupe_key
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: CreateInboxItemUnlessDuplicate :execrows
-- Returns 0 when a row with the same project and dedupe_key already exists. Unlike a
-- unique violation, the conflict does not abort the caller's transaction.
INSERT INTO engine.inbox (
    project_id,
    instance_id,
    run_id,
    history_id,
    kind,
    payload,
    available_at,
    dedupe_key
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (project_id, dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING;

-- name: ListPendingInboxByRun :many
-- Only a timer waits for available_at. Signal and cancel rows take available_at from the
-- writer's clock, which NOW() (the start of this transaction) can trail.
SELECT *
FROM engine.inbox
WHERE run_id = $1
  AND status = 'pending'
  AND (kind <> 'timer' OR available_at <= NOW())
ORDER BY available_at ASC, ordinal ASC;

-- name: CountOpenInboxByRun :one
SELECT COUNT(*)
FROM engine.inbox
WHERE run_id = $1
  AND status IN ('pending', 'claimed')
  AND kind <> 'cancel';

-- name: ListOpenInboxItemsByRunAndKind :many
SELECT *
FROM engine.inbox
WHERE run_id = $1
  AND kind = $2
  AND status IN ('pending', 'claimed')
ORDER BY available_at ASC, ordinal ASC;

-- name: ListDiscardedTimerInboxItemsByRun :many
SELECT *
FROM engine.inbox
WHERE run_id = $1
  AND kind = 'timer'
  AND status = 'discarded'
ORDER BY available_at ASC, ordinal ASC;

-- name: ListDueTimerRunIDs :many
SELECT DISTINCT run_id
FROM engine.inbox
WHERE kind = 'timer'
  AND run_id IS NOT NULL
  AND status = 'pending'
  AND available_at <= NOW()
ORDER BY run_id ASC;

-- name: ListDueTimerRunIDsByProject :many
SELECT DISTINCT run_id
FROM engine.inbox
WHERE project_id = $1
  AND kind = 'timer'
  AND run_id IS NOT NULL
  AND status = 'pending'
  AND available_at <= NOW()
ORDER BY run_id ASC;

-- name: NextTimerDelayMS :one
-- Milliseconds until the earliest pending timer that is not due yet. The
-- database clock measures both ends, so clock skew cannot make it negative.
SELECT CEIL(EXTRACT(EPOCH FROM available_at - NOW()) * 1000)::bigint AS delay_ms
FROM engine.inbox
WHERE kind = 'timer'
  AND run_id IS NOT NULL
  AND status = 'pending'
  AND available_at > NOW()
ORDER BY available_at ASC
LIMIT 1;

-- name: NextTimerDelayMSByProject :one
SELECT CEIL(EXTRACT(EPOCH FROM available_at - NOW()) * 1000)::bigint AS delay_ms
FROM engine.inbox
WHERE project_id = $1
  AND kind = 'timer'
  AND run_id IS NOT NULL
  AND status = 'pending'
  AND available_at > NOW()
ORDER BY available_at ASC
LIMIT 1;

-- name: MarkInboxProcessed :one
UPDATE engine.inbox
SET status = 'processed',
    resolved_at = NOW(),
    claimed_by = NULL,
    claimed_at = NULL,
    lease_expires_at = NULL,
    updated_at = NOW()
WHERE id = $1
  AND status = 'pending'
RETURNING *;

-- name: MarkInboxDiscarded :one
UPDATE engine.inbox
SET status = 'discarded',
    resolved_at = NOW(),
    claimed_by = NULL,
    claimed_at = NULL,
    lease_expires_at = NULL,
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: DiscardOpenInboxItemsByRun :many
UPDATE engine.inbox
SET status = 'discarded',
    resolved_at = NOW(),
    claimed_by = NULL,
    claimed_at = NULL,
    lease_expires_at = NULL,
    updated_at = NOW()
WHERE run_id = $1
  AND status IN ('pending', 'claimed')
RETURNING *;

-- name: MovePendingSignalsAndCancelsToRun :execrows
-- Continue-as-new hands the signals and cancel requests that a run did not take to the
-- next run of its instance. Their available_at and ordinal keep their order. A cancel the
-- run took is not handed on: that run's code saw it and chose to continue as new.
UPDATE engine.inbox
SET run_id = sqlc.arg(next_run_id)::uuid,
    updated_at = NOW()
WHERE run_id = sqlc.arg(run_id)::uuid
  AND kind IN ('signal', 'cancel')
  AND status = 'pending';

-- name: DiscardOpenTimerInboxItem :execrows
-- A cancel request ended the workflow's wait on this timer. The run goes on, and the
-- timer must not wake it.
UPDATE engine.inbox
SET status = 'discarded',
    resolved_at = NOW(),
    claimed_by = NULL,
    claimed_at = NULL,
    lease_expires_at = NULL,
    updated_at = NOW()
WHERE run_id = sqlc.arg(run_id)::uuid
  AND kind = 'timer'
  AND payload->>'timer_key' = sqlc.arg(timer_key)::text
  AND status IN ('pending', 'claimed');

-- name: ClearInboxHistoryByRun :execrows
UPDATE engine.inbox
SET history_id = NULL,
    updated_at = NOW()
WHERE run_id = $1
  AND history_id IS NOT NULL;

-- name: DeleteInboxByRun :execrows
DELETE FROM engine.inbox
WHERE run_id = $1;
