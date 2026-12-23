-- Folders of one repository are one project without a question, and temporary folders are told apart.

-- 1 when the folder is one that a program or a person made for a short time, such as that of a test run,
-- 0 when it is not, and NULL when nobody looked. It is no text to read, so it stays when the path goes.
ALTER TABLE repositories ADD COLUMN temporary INTEGER CHECK (temporary IN (0, 1));

-- 1 when Continua joined the two itself, because both have the same address on a server. Such a row goes
-- away when that is not so any more.
ALTER TABLE same_projects ADD COLUMN automatic INTEGER NOT NULL DEFAULT 0 CHECK (automatic IN (0, 1));

-- A project that the user keeps apart from its copies has a row about itself with same = 0, so that it
-- stays apart from later ones too. The answers about two folders with only one name say nothing now.
INSERT OR IGNORE INTO same_projects (project, other, same, answered_at)
SELECT same_projects.project, same_projects.project, 0, same_projects.answered_at
FROM same_projects
JOIN repositories AS mine ON mine.id = same_projects.project
JOIN repositories AS theirs ON theirs.id = same_projects.other
WHERE same_projects.same = 0 AND mine.remote = theirs.remote;
DELETE FROM same_projects WHERE same = 0 AND project <> other;
