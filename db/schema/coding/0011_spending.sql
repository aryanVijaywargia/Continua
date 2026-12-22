-- What the tokens of an answer were for. Like the totals this is computed again after each change
-- (internal/coding/spending.go), and it is 0 for a step that is no answer.
--
-- setup is what is there before the work begins: instructions, tools and skills. history is the
-- conversation that the model reads again from the cache. lost is text that it had read before and
-- that had to be paid as new text. The rest of the input is new text, and the output is the output.
ALTER TABLE steps ADD COLUMN setup_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN history_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN lost_tokens INTEGER NOT NULL DEFAULT 0;

-- The parts of cost_nanos, 0 without a price. The rest is that of the new text.
ALTER TABLE steps ADD COLUMN setup_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN history_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN lost_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN output_nanos INTEGER NOT NULL DEFAULT 0;

-- The sums of the main agent, over the answers that count in the session. long is the whole cost of
-- the answers that read a long conversation.
ALTER TABLE sessions ADD COLUMN main_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN setup_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN lost_nanos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN long_nanos INTEGER NOT NULL DEFAULT 0;

-- How many tokens the first answer of the main agent read, and how often the cache was lost after a
-- pause and after a change of the model.
ALTER TABLE sessions ADD COLUMN setup_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN lost_times INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN lost_by_pause INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN lost_by_model INTEGER NOT NULL DEFAULT 0;

-- The first long answer, and the one that lost the most.
ALTER TABLE sessions ADD COLUMN long_source INTEGER;
ALTER TABLE sessions ADD COLUMN long_seq INTEGER;
ALTER TABLE sessions ADD COLUMN lost_source INTEGER;
ALTER TABLE sessions ADD COLUMN lost_seq INTEGER;
