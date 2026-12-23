-- What the user's own agent repaired in skills because they asked for it. Nothing is changed in a skill before the
-- user saves it.
CREATE TABLE repairs (
    id         INTEGER NOT NULL PRIMARY KEY,
    -- The fault that the user saw, as in the facts of a skill.
    kind       TEXT    NOT NULL,
    -- The names of the skills, as JSON.
    skills     TEXT    NOT NULL,
    agent      TEXT    NOT NULL,
    state      TEXT    NOT NULL CHECK (state IN ('working', 'ready', 'saved', 'undone', 'discarded', 'stopped', 'failed')),
    -- What the agent said at the end, why it failed in the words of Continua, and what its program said about that.
    says       TEXT,
    problem    TEXT,
    quote      TEXT,
    started_at INTEGER NOT NULL,
    -- When the server with the agent last said that it works. Another server must not take it for a dead one.
    alive_at   INTEGER NOT NULL,
    ended_at   INTEGER,
    decided_at INTEGER
) STRICT;

-- The files that the agent changed. Only ready and saved repairs have some.
CREATE TABLE repair_files (
    repair  INTEGER NOT NULL REFERENCES repairs (id) ON DELETE CASCADE,
    place   INTEGER NOT NULL,
    skill   TEXT    NOT NULL,
    -- The path of the file, and the folder of the project that it must be in, or '' for one of the user.
    file    TEXT    NOT NULL,
    project TEXT    NOT NULL,
    -- NULL for a new file.
    before  TEXT,
    after   TEXT    NOT NULL,
    -- 1 from just before the file changes, so that a repair which is ready can have one after a crash.
    saved   INTEGER NOT NULL DEFAULT 0 CHECK (saved IN (0, 1)),
    PRIMARY KEY (repair, place)
) STRICT;
