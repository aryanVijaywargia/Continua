-- The undo of a run (#602): one row for each original step that a user, or an SDK program that
-- opted in, chose to undo. The compensation itself is a step of kind undo with compensates_seq.
-- A step has at most one of each, whatever number of times somebody undoes it.
CREATE TABLE engine_undo_items (
    run_id       TEXT    NOT NULL REFERENCES engine_runs (id) ON DELETE CASCADE,
    -- The original step.
    seq          INTEGER NOT NULL,
    -- The undo plan that the item is in, from 1. A request while a plan is open adds to it.
    plan         INTEGER NOT NULL CHECK (plan >= 1),
    -- NULL while the plan waits for the item. A cannot_undo item never holds up its plan.
    outcome      TEXT    CHECK (outcome IN ('done', 'skipped', 'cannot_undo')),
    -- What the user wrote with a done or skipped by hand.
    note         TEXT,
    requested_at INTEGER NOT NULL,
    ended_at     INTEGER,
    PRIMARY KEY (run_id, seq)
) STRICT;

-- The items that a plan waits for: executors ask for them all the time, and few exist.
CREATE INDEX idx_engine_undo_items_open ON engine_undo_items (run_id, seq) WHERE outcome IS NULL;

-- The last attempt of the step that can have run: its executor and its start. executor_id names
-- the one that got the result last, which can be another account or another directory, and a
-- compensation needs the one that ran the call. When a call that would run again does not go
-- upstream after all, the attempt before it counts again. ran_executor_id is NULL for a resumed
-- step from before this version.
ALTER TABLE engine_steps ADD COLUMN ran_executor_id TEXT;
ALTER TABLE engine_steps ADD COLUMN ran_at INTEGER;
ALTER TABLE engine_steps ADD COLUMN ran_before_executor_id TEXT;
ALTER TABLE engine_steps ADD COLUMN ran_before_at INTEGER;
UPDATE engine_steps SET ran_executor_id = CASE WHEN resumed = 0 THEN executor_id END, ran_at = started_at
WHERE started_at IS NOT NULL;
