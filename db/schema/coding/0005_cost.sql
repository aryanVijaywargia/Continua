-- What the answers would cost at the list prices of the APIs, in billionths of a dollar.

-- What an answer wrote to the cache for an hour, and 1 for one in the fast mode: both cost more.
ALTER TABLE steps ADD COLUMN cache_write_long_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN fast INTEGER NOT NULL DEFAULT 0 CHECK (fast IN (0, 1));

-- NULL for a step that is no answer, and for a model without a known price.
ALTER TABLE steps ADD COLUMN cost_nanos INTEGER;

-- The sum over the steps that count in the session, and how many answers with tokens have no
-- price, so that the sum is too low.
ALTER TABLE sessions ADD COLUMN cost_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN unpriced_answers INTEGER NOT NULL DEFAULT 0;

-- The version of the price list that the costs are from. 0 stands for none.
ALTER TABLE settings ADD COLUMN price_version INTEGER NOT NULL DEFAULT 0;

-- 1 when the main file of a deleted session was not there. Only the subagents of that file are
-- deleted then, and the file itself can belong to another session.
ALTER TABLE deleted_sessions ADD COLUMN only_subagents INTEGER NOT NULL DEFAULT 0 CHECK (only_subagents IN (0, 1));
