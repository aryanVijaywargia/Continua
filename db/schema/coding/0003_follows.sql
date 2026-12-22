-- The main_key of the session that this one goes on from, when its history names it and has no
-- copy of the earlier steps, or NULL. That session can come later, or never.
ALTER TABLE sessions ADD COLUMN follows_key TEXT;

CREATE INDEX idx_sessions_follows_key ON sessions (follows_key) WHERE follows_key IS NOT NULL;
