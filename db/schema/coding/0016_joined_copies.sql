-- Folders of one repository are one project without a question, and temporary folders are told apart.

-- 1 when the folder is one that a program or a person made for a short time, such as that of a test run,
-- 0 when it is not, and NULL when nobody looked. It is no text to read, so it stays when the path goes.
ALTER TABLE repositories ADD COLUMN temporary INTEGER CHECK (temporary IN (0, 1));

-- 1 when Continua joined the two itself, because both have the same address on a server. Such a row goes
-- away when that is not so any more.
ALTER TABLE same_projects ADD COLUMN automatic INTEGER NOT NULL DEFAULT 0 CHECK (automatic IN (0, 1));
