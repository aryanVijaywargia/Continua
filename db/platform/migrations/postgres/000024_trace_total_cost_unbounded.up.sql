-- Ingest now computes trace totals in its own transaction (#441), so a sum that
-- overflowed would fail the ingest. One span's cost fits NUMERIC(12,6); the sum of a
-- trace's spans need not. Dropping the precision limit rewrites no rows, so the
-- ACCESS EXCLUSIVE lock is held only for this catalog change. 000025 repairs the
-- totals in a separate transaction that takes only row locks.
ALTER TABLE traces ALTER COLUMN total_cost TYPE NUMERIC;
