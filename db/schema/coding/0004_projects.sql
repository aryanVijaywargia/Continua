-- The project that each folder belongs to, and the machine of each session.

-- The folder that stands for the project: the repository that this folder is in, or a
-- worktree of, else the folder itself. It is also a row here. NULL is no project, as for the
-- home folder. The answer stays when the folder is deleted, because nothing can say it then.
ALTER TABLE repositories ADD COLUMN project TEXT REFERENCES repositories (id);
UPDATE repositories SET project = id;

CREATE INDEX idx_repositories_project ON repositories (project);

-- The machines that have sessions here. A key in sessions and sources names a file of this one;
-- a file of another machine needs the id of that machine in its key.
CREATE TABLE machines (
    id   TEXT    NOT NULL PRIMARY KEY,
    -- The name of the host, or '' until the file is opened on it.
    name TEXT    NOT NULL,
    -- 1 for the machine that Continua runs on.
    here INTEGER NOT NULL CHECK (here IN (0, 1))
) STRICT;

CREATE UNIQUE INDEX idx_machines_here ON machines (here) WHERE here = 1;
INSERT INTO machines (id, name, here) VALUES (lower(hex(randomblob(8))), '', 1);

ALTER TABLE sessions ADD COLUMN machine TEXT REFERENCES machines (id);
UPDATE sessions SET machine = (SELECT id FROM machines WHERE here = 1);
