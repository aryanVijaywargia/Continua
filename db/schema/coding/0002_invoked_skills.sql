-- Skills that a session had in use although no step says so, and ids of history files that
-- never come back.

-- When the agent last said that it had started the skill, or NULL. It repeats that after a
-- compaction, so this is a use only for a session without another sign of one.
ALTER TABLE listed_extensions ADD COLUMN invoked_at INTEGER;

-- The highest id of a history file that is gone. A link to a step has the id of its file, so
-- another file must not get it.
ALTER TABLE settings ADD COLUMN last_source INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER keep_last_source AFTER DELETE ON sources BEGIN
    UPDATE settings SET last_source = max(last_source, old.id);
END;
