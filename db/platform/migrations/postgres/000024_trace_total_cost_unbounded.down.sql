-- Narrowing back to NUMERIC(12,6) rewrites the whole traces table under an ACCESS
-- EXCLUSIVE lock. It fails with "numeric field overflow" if any trace has a
-- total_cost of $1,000,000 or more; lower those totals before you roll back.
ALTER TABLE traces ALTER COLUMN total_cost TYPE NUMERIC(12, 6);
