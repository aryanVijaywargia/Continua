-- The repaired totals stay, and the deleted rollup jobs had nothing left to do.
ALTER TABLE traces ALTER COLUMN total_cost TYPE NUMERIC(12, 6);
