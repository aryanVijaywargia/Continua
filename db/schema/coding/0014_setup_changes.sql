-- What the user switched off in the setup of their agents with Continua, or wants to keep. The
-- setup itself is only read when somebody asks for it, and is not stored.
CREATE TABLE setup_changes (
    id        INTEGER NOT NULL PRIMARY KEY,
    -- The id of the skill, the server or the rule, which says what and where it is.
    item      TEXT    NOT NULL,
    agent     TEXT    NOT NULL,
    kind      TEXT    NOT NULL,
    name      TEXT    NOT NULL,
    -- The folder of the project, or '' for the whole setup.
    project   TEXT    NOT NULL,
    -- The id of the habit that it answers, or ''.
    subject   TEXT    NOT NULL,
    state     TEXT    NOT NULL CHECK (state IN ('off', 'kept', 'back')),
    -- How to undo it, as JSON: only the entry that changed, never the rest of the file, which can
    -- have secrets. For a rule it has the lines of the rule. NULL when there is nothing to undo.
    edit      TEXT,
    at        INTEGER NOT NULL,
    undone_at INTEGER
) STRICT;

CREATE INDEX idx_setup_changes_item ON setup_changes (item, state);
