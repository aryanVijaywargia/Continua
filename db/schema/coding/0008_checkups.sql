-- The projects whose sessions the user lets Continua read, when it may not read all sessions of
-- the agent. The project is an id of repositories, which has no row before its first session.
CREATE TABLE project_consents (
    agent    TEXT    NOT NULL,
    project  TEXT    NOT NULL,
    given_at INTEGER NOT NULL,
    PRIMARY KEY (agent, project)
) STRICT;

-- The check-ups of a project.
CREATE TABLE checkups (
    id      INTEGER NOT NULL PRIMARY KEY,
    project TEXT    NOT NULL,
    at      INTEGER NOT NULL,
    -- The ids of the claims that it had, as a JSON list. The next one says what is new.
    claims  TEXT    NOT NULL,
    -- What the agent of the user wrote about it. Private text, NULL when there is none.
    summary TEXT
) STRICT;

CREATE INDEX idx_checkups_project ON checkups (project, at);
