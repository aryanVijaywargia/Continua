-- A start request stores a fingerprint of what it asked for (instance key, definition,
-- and input), so a retry that reuses its request_key with a different request is
-- refused instead of getting the original run (#401). Rows from before this change keep
-- NULL and are not checked.
ALTER TABLE engine.request_dedupe ADD COLUMN request_fingerprint TEXT;
