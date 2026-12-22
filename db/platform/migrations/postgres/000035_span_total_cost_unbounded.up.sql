-- NUMERIC(12,6) stored a cost below $0.0000005 as 0, so 500 spans of $0.0000004 gave a trace
-- of $0 (#373). Dropping the limit rewrites no rows, so the ACCESS EXCLUSIVE lock is held
-- only for this catalog change. Costs that were rounded before stay as they are.
ALTER TABLE spans ALTER COLUMN total_cost TYPE NUMERIC;
