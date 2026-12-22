-- What the main agent said about tests at the end of a request, and what ran before it. Like the
-- totals this is computed again after each change (internal/coding/said.go).

-- 1 for a test run that ran no test.
ALTER TABLE commands ADD COLUMN ran_nothing INTEGER NOT NULL DEFAULT 0 CHECK (ran_nothing IN (0, 1));

-- The answers that say that the tests pass. There is no text here, so a row stays when the text
-- of its answer goes.
CREATE TABLE said_passed (
    source       INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    seq          INTEGER NOT NULL,
    session      INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    at           INTEGER NOT NULL,
    -- What the last test run before the answer showed. not_run: the session has no command that
    -- can be a test run. unknown: nobody can say it.
    shown        TEXT    NOT NULL CHECK (shown IN ('passed', 'failed', 'no_tests', 'not_run', 'unknown')),
    -- That run, or NULL for not_run and unknown.
    check_source INTEGER,
    check_seq    INTEGER,
    PRIMARY KEY (source, seq)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_said_passed_session ON said_passed (session);

-- How many of them are failed, no_tests or not_run, and the first of those.
ALTER TABLE sessions ADD COLUMN said_wrongly INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN said_wrongly_source INTEGER;
ALTER TABLE sessions ADD COLUMN said_wrongly_seq INTEGER;

-- When something ran that no tool call of the file shows: a command that the user ran in the prompt
-- of the agent, or the work before a file that starts with a summary of it.
CREATE TABLE work_elsewhere (
    source INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    at     INTEGER NOT NULL,
    PRIMARY KEY (source, at)
) STRICT, WITHOUT ROWID;
