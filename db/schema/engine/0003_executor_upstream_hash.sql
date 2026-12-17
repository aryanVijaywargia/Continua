-- The SHA-256, in lowercase hex, of the exact upstream of an executor (#150): of the
-- arguments of its command with a NUL byte between them, or of its URL. upstream_argv and
-- upstream_url are for people, with a placeholder for each secret. An undo goes only to an
-- executor with the same hash and cwd (#603).
ALTER TABLE engine_executors ADD COLUMN upstream_sha256 TEXT;
