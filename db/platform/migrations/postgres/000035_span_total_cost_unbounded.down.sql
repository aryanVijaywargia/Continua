-- Narrowing back to NUMERIC(12,6) rewrites the whole spans table under an ACCESS EXCLUSIVE
-- lock and rounds each cost to 6 decimals.
ALTER TABLE spans ALTER COLUMN total_cost TYPE NUMERIC(12, 6);
