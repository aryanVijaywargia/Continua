-- Skills that a session had in use although no step says so, ids of history files that never
-- come back, and which checks are the main command of their line.

-- When the agent last said that it had started the skill, or NULL. It repeats that after a
-- compaction, so this is a use only for a session without another sign of one.
ALTER TABLE listed_extensions ADD COLUMN invoked_at INTEGER;

-- The highest id of a history file that is gone. A link to a step has the id of its file, so
-- another file must not get it.
ALTER TABLE settings ADD COLUMN last_source INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER keep_last_source AFTER DELETE ON sources BEGIN
    UPDATE settings SET last_source = max(last_source, old.id);
END;
-- The time is higher than any id so far, also of a file of the section that was deleted.
UPDATE settings SET last_source = unixepoch();

-- 1 when the check is the main command of the line, so that other runs of the same script are
-- runs of the check too.
ALTER TABLE commands ADD COLUMN check_by_main INTEGER NOT NULL DEFAULT 0 CHECK (check_by_main IN (0, 1));
