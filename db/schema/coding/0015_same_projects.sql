-- Which project folders are one project: a folder that was moved, or a second copy of a repository.

-- A hash of the address that a repository has on a server, without the user in it, or NULL when nothing
-- said one. It is no text to read, so it stays when the path goes.
ALTER TABLE repositories ADD COLUMN remote TEXT;

-- What the user said about two projects. same is 1 when the project counts as the other one, and 0 when
-- they are two, so that nobody asks again. A project keeps its own rows, so that this can be undone, and
-- the other one can count as a third.
CREATE TABLE same_projects (
    project     TEXT    NOT NULL,
    other       TEXT    NOT NULL,
    same        INTEGER NOT NULL CHECK (same IN (0, 1)),
    answered_at INTEGER NOT NULL,
    PRIMARY KEY (project, other)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX idx_same_projects_joined ON same_projects (project) WHERE same = 1;

-- Each project that counts as another one, with the last one of the chain. One that became a part of
-- another repository is no project any more, and one whose other project is gone counts as itself.
CREATE VIEW joined_projects AS
WITH RECURSIVE
    steps_to AS (
        SELECT mine.id AS project, coalesce(theirs.project, theirs.id) AS other
        FROM same_projects
        JOIN repositories AS mine ON mine.id = same_projects.project AND coalesce(mine.project, mine.id) = mine.id
        JOIN repositories AS theirs ON theirs.id = same_projects.other
        WHERE same_projects.same = 1 AND coalesce(theirs.project, theirs.id) <> mine.id
    ),
    chains AS (
        SELECT steps_to.project, steps_to.other, 1 AS length FROM steps_to
        UNION ALL
        SELECT chains.project, steps_to.other, chains.length + 1
        FROM chains JOIN steps_to ON steps_to.project = chains.other
        WHERE chains.length < 100
    )
SELECT chains.project, chains.other FROM chains WHERE chains.other NOT IN (SELECT steps_to.project FROM steps_to);
