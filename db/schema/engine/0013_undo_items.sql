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

-- The executor that last ran the call of the step. executor_id names the one that got the
-- result last, which can be another account or another directory: a compensation needs this one.
-- It is NULL for a step that did not run, and for a resumed step from before this version.
ALTER TABLE engine_steps ADD COLUMN ran_executor_id TEXT;
UPDATE engine_steps SET ran_executor_id = executor_id WHERE resumed = 0 AND started_at IS NOT NULL;
