-- Each project gets a random key hash that no issued key matches, so it needs a new
-- key before a request can authenticate with one.
ALTER TABLE projects ADD COLUMN api_key_hash TEXT;
UPDATE projects SET api_key_hash = encode(sha256(gen_random_uuid()::text::bytea), 'hex');
ALTER TABLE projects ALTER COLUMN api_key_hash SET NOT NULL;
CREATE INDEX IF NOT EXISTS idx_projects_api_key ON projects (api_key_hash);

DROP INDEX IF EXISTS idx_projects_name;
