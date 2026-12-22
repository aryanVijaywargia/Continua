-- The two problems of a session that need the order of its steps. Like the other totals they
-- are computed again after each change (internal/coding/problems.go).

-- The last check of the session, when it failed, or NULL.
ALTER TABLE sessions ADD COLUMN failed_check_source INTEGER;
ALTER TABLE sessions ADD COLUMN failed_check_seq INTEGER;

-- How often one command failed with nothing that could help between, and its first run. 0 and
-- NULL when none did so 3 times.
ALTER TABLE sessions ADD COLUMN failed_again INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN failed_again_source INTEGER;
ALTER TABLE sessions ADD COLUMN failed_again_seq INTEGER;

-- The version of the code that computed the totals. 0 stands for that before this file.
ALTER TABLE settings ADD COLUMN totals_version INTEGER NOT NULL DEFAULT 0;
