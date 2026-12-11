-- Projects have a name and no API key (#438). A request picks its project by name, so
-- a name must name one project. Older databases can hold duplicate names: the oldest
-- project keeps the name and each later one gets its id as a suffix, so no project and
-- no data is lost.
UPDATE projects AS p
SET name = p.name || ' (' || p.id::text || ')', updated_at = NOW()
FROM (
    SELECT id, row_number() OVER (PARTITION BY name ORDER BY created_at, id) AS position
    FROM projects
) AS ranked
WHERE p.id = ranked.id
    AND ranked.position > 1;

CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_name ON projects (name);

-- Dropping the column drops idx_projects_api_key with it.
ALTER TABLE projects DROP COLUMN api_key_hash;
