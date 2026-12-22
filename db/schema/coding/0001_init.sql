-- The coding agents section: what Continua has read of the session histories of coding
-- agents. It is in a file of its own, coding.db, which has no platform table, and which
-- internal/coding creates when the user lets Continua read the histories. Once a release
-- ships this file, it is immutable: change the schema in a new 0002_<name>.sql.
--
-- Types follow db/schema/0001_init.sql: times are INTEGER microseconds since the Unix epoch
-- and booleans are INTEGER 0 or 1. Ids that only this file uses are INTEGER rowids.
--
-- Private text (prompts, answers, commands, paths, results, titles, branches) is in texts,
-- in the first columns of commands and in repositories, and nowhere else, so it can go while
-- the numbers stay.

CREATE TABLE settings (
    id             INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    -- 1 stores no private text.
    hide_text      INTEGER NOT NULL CHECK (hide_text IN (0, 1)),
    -- 0 keeps the text for ever.
    keep_text_days INTEGER NOT NULL CHECK (keep_text_days IN (0, 30, 90)),
    -- 1 from the removal of stored text until the file is rebuilt without it.
    rebuild_needed INTEGER NOT NULL CHECK (rebuild_needed IN (0, 1))
) STRICT;

INSERT INTO settings (id, hide_text, keep_text_days, rebuild_needed) VALUES (1, 0, 90, 0);

-- The agents whose histories the user lets Continua read.
CREATE TABLE consents (
    agent    TEXT    NOT NULL PRIMARY KEY,
    given_at INTEGER NOT NULL
) STRICT;

-- The sessions that the user deleted here while the agent's own file is still there. The
-- reader does not read them again.
CREATE TABLE deleted_sessions (
    main_key   TEXT    NOT NULL PRIMARY KEY,
    deleted_at INTEGER NOT NULL
) STRICT;

-- What the user said about a finding. A finding is not stored: it is found again from the
-- steps at each look.
CREATE TABLE finding_answers (
    -- A hash of the repository, the agent and what came back.
    finding       TEXT    NOT NULL PRIMARY KEY,
    kind          TEXT    NOT NULL,
    state         TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'applied', 'rejected')),
    reason        TEXT,
    -- The skill that the user made.
    skill         TEXT,
    decided_at    INTEGER,
    verdict       TEXT    CHECK (verdict IN ('right', 'wrong')),
    review_reason TEXT
) STRICT;

CREATE TABLE repositories (
    -- A hash of the folder.
    id   TEXT NOT NULL PRIMARY KEY,
    -- Private text: NULL when the text is hidden.
    name TEXT,
    path TEXT
) STRICT;

CREATE TABLE sessions (
    id                 INTEGER NOT NULL PRIMARY KEY,
    agent              TEXT    NOT NULL,
    -- The name of the main history file. A second file with the same name, in another
    -- folder, gets a suffix.
    public_id          TEXT    NOT NULL UNIQUE,
    -- A hash of the place of the main history file, whether or not the file is there.
    main_key           TEXT    NOT NULL UNIQUE,
    -- The name of the main history file without a suffix.
    file_name          TEXT    NOT NULL,
    -- From the main file, or from the first subagent when there is none.
    repository         TEXT    REFERENCES repositories (id),
    agent_version      TEXT,

    -- What decides which session owns a message that several have (internal/coding/owner.go).
    -- NULL when other sessions have every message of this one.
    first_unshared_at  INTEGER,
    last_message_at    INTEGER,
    shares_messages    INTEGER NOT NULL DEFAULT 0 CHECK (shares_messages IN (0, 1)),

    -- Computed again from the steps after each change, never added up. They leave out
    -- inherited steps.
    started_at         INTEGER,
    last_activity_at   INTEGER,
    length_us          INTEGER NOT NULL DEFAULT 0,
    longest_command_us INTEGER,
    input_tokens       INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
    output_tokens      INTEGER NOT NULL DEFAULT 0,
    request_count      INTEGER NOT NULL DEFAULT 0,
    step_count         INTEGER NOT NULL DEFAULT 0,
    unmarked_failures  INTEGER NOT NULL DEFAULT 0,
    blocked_calls      INTEGER NOT NULL DEFAULT 0,
    compactions        INTEGER NOT NULL DEFAULT 0,
    -- The part of output_tokens that subagents wrote.
    subagent_output_tokens INTEGER NOT NULL DEFAULT 0,
    -- The session that the last inherited message of the main file counts in.
    continued_from     INTEGER REFERENCES sessions (id) ON DELETE SET NULL,
    inherited_steps    INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX idx_sessions_continued_from ON sessions (continued_from);

-- One history file: the main file of a session or the file of one of its subagents.
CREATE TABLE sources (
    id             INTEGER NOT NULL PRIMARY KEY,
    session        INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    -- A hash of the file's place. The path itself is private text, and nothing needs it.
    file_key       TEXT    NOT NULL UNIQUE,
    -- '' for the main file.
    subagent_id    TEXT    NOT NULL,
    -- The type of the subagent, and the id of the tool call that started it.
    subagent_name  TEXT,
    started_by     TEXT,
    -- The first folder that the file names, and the agent's version in its last record.
    repository     TEXT    REFERENCES repositories (id),
    agent_version  TEXT,

    -- How far the reader is. A batch of rows and these columns commit together.
    read_offset    INTEGER NOT NULL DEFAULT 0,
    -- Of the bytes around the start and before read_offset, to see a file that was
    -- written again.
    fingerprint    TEXT    NOT NULL DEFAULT '',
    file_size      INTEGER NOT NULL DEFAULT 0,
    modified_at    INTEGER NOT NULL DEFAULT 0,
    -- The version of the reader that read the file. The reader starts again at a file that
    -- another version read.
    reader_version INTEGER NOT NULL DEFAULT 0,
    -- 1 when the file was gone at the last look. What was read of it stays.
    missing        INTEGER NOT NULL DEFAULT 0 CHECK (missing IN (0, 1)),
    -- What the reader needs to go on, as JSON. It has no private text.
    reader_state   TEXT    NOT NULL DEFAULT '',

    records        INTEGER NOT NULL DEFAULT 0,
    known_records  INTEGER NOT NULL DEFAULT 0,
    skipped_lines  INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX idx_sources_session ON sources (session, subagent_id);

-- What can be in several history files, because a continued session starts with a copy of
-- the old one: an answer of the model, a prompt or a compaction. It counts in one of them.
CREATE TABLE messages (
    id         INTEGER NOT NULL PRIMARY KEY,
    source     INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    session    INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    -- The agent's id of the message, the same in every copy.
    key        TEXT    NOT NULL,
    at         INTEGER NOT NULL,
    -- The source that owns the message; NULL when this one does.
    counted_in INTEGER,
    UNIQUE (key, source)
) STRICT;

CREATE INDEX idx_messages_source ON messages (source);
CREATE INDEX idx_messages_session ON messages (session, at);

-- One prompt of the user, or the task that a subagent got.
CREATE TABLE requests (
    source     INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    number     INTEGER NOT NULL CHECK (number >= 1),
    record_id  TEXT    NOT NULL,
    -- Several prompts can have the same one.
    prompt_id  TEXT,
    -- 1 for a prompt that a person typed; 0 for one of a program, a schedule or a parent agent.
    typed      INTEGER NOT NULL CHECK (typed IN (0, 1)),
    -- The first answer, whose owner the request follows; the prompt itself before that.
    message    INTEGER NOT NULL,
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL,
    first_seq  INTEGER,
    PRIMARY KEY (source, number)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX idx_requests_record ON requests (record_id, source);

CREATE TABLE steps (
    source             INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    seq                INTEGER NOT NULL CHECK (seq >= 1),
    -- The number of the request; 0 for a step before the first one.
    request            INTEGER NOT NULL,
    -- The agent's id of the answer, of the tool call or of the compaction.
    source_id          TEXT    NOT NULL,
    kind               TEXT    NOT NULL CHECK (kind IN ('LLM', 'TOOL', 'COMPACTION')),
    -- The tool, or the model of an answer.
    name               TEXT    NOT NULL,
    -- The answer that the step belongs to: its owner owns the step.
    message            INTEGER NOT NULL,
    started_at         INTEGER NOT NULL,
    ended_at           INTEGER,
    mark               TEXT    CHECK (mark IN ('ok', 'error', 'denied', 'hook_blocked', 'interrupted', 'no_result')),
    -- 1 for a shell command.
    is_command         INTEGER NOT NULL CHECK (is_command IN (0, 1)),
    -- As the history has them, also for an inherited step: a sum must leave those out.
    input_tokens       INTEGER NOT NULL,
    cache_write_tokens INTEGER NOT NULL,
    cache_read_tokens  INTEGER NOT NULL,
    output_tokens      INTEGER NOT NULL,
    -- The subagent that the call started, when its result names it.
    started_subagent   TEXT,
    -- The skill that the call started.
    skill              TEXT,
    PRIMARY KEY (source, seq)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX idx_steps_source_id ON steps (source_id, source);

-- Private text, masked and cut.
CREATE TABLE texts (
    source         INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    role           TEXT    NOT NULL CHECK (role IN (
                       'title', 'branch', 'task', 'prompt', 'step_title', 'input', 'output')),
    -- The number of the request for a prompt, the seq for a text of a step, else 0.
    n              INTEGER NOT NULL,
    at             INTEGER NOT NULL,
    state          TEXT    NOT NULL CHECK (state IN ('stored', 'hidden', 'expired')),
    text           TEXT,
    original_bytes INTEGER NOT NULL,
    cut            INTEGER NOT NULL CHECK (cut IN (0, 1)),
    masked         INTEGER NOT NULL,
    PRIMARY KEY (source, role, n),
    CHECK ((state = 'stored') = (text IS NOT NULL))
) STRICT;

-- One shell command. Its order, times and mark are those of its step.
CREATE TABLE commands (
    source      INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    seq         INTEGER NOT NULL,
    -- Private text, NULL when it is hidden or too old: the masked command, and what
    -- internal/coding/shell makes of it. A command that is no valid shell has only the
    -- first one.
    command     TEXT,
    -- The program that does the work and its subcommand, such as go and test.
    program     TEXT,
    subcommand  TEXT,
    -- The command with equal words for paths, numbers and hashes, to compare it.
    normalized  TEXT,
    -- The line of the output that shows that the check failed.
    evidence    TEXT,

    -- 1 when the command changes nothing, such as ls or git status.
    reads_only  INTEGER NOT NULL CHECK (reads_only IN (0, 1)),
    exit_code   INTEGER,
    -- Why the command failed, or NULL when the output does not say.
    error_class TEXT    CHECK (error_class IN (
                    'not_found', 'unknown_flag', 'no_such_file', 'no_match', 'timeout', 'permission')),
    -- For a test, build, lint or type check, what the output shows, as in the contract.
    check_tool    TEXT,
    check_verdict TEXT  CHECK (check_verdict IN ('passed', 'failed', 'unknown')),
    -- 1 when the shell returns the result of the next command in the pipe, not that of the
    -- check.
    feeds_pipe    INTEGER NOT NULL CHECK (feeds_pipe IN (0, 1)),
    -- shell.CheckVersion. Verdicts of two versions cannot be compared.
    check_version INTEGER NOT NULL,
    PRIMARY KEY (source, seq),
    CHECK ((check_tool IS NULL) = (check_verdict IS NULL))
) STRICT;

CREATE INDEX idx_commands_program ON commands (program, subcommand);

-- A step with what the pages show of it. The problem is '' for a quiet step, and the first one
-- that fits for the others: a failed check without a mark, a call that did not run, a marked
-- error, or a command of 5 minutes or more.
CREATE VIEW step_details AS
SELECT steps.*,
       CAST(CASE
           WHEN steps.mark = 'ok' AND commands.check_verdict = 'failed' THEN 'unmarked_failure'
           WHEN steps.mark IN ('denied', 'hook_blocked') THEN 'blocked'
           WHEN steps.mark = 'error' THEN 'error'
           WHEN steps.is_command = 1 AND steps.ended_at - steps.started_at >= 300000000 THEN 'long_wait'
           ELSE ''
       END AS TEXT) AS problem,
       messages.counted_in,
       commands.check_tool, commands.check_verdict, commands.evidence, commands.feeds_pipe,
       title.text AS title
FROM steps
JOIN messages ON messages.id = steps.message
LEFT JOIN commands ON commands.source = steps.source AND commands.seq = steps.seq
LEFT JOIN texts AS title ON title.source = steps.source AND title.role = 'step_title' AND title.n = steps.seq;

-- The skills and MCP servers that the agent could use. The uses are in steps: skill, and a
-- name mcp__<server>__<tool>.
CREATE TABLE listed_extensions (
    source INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    kind   TEXT    NOT NULL CHECK (kind IN ('skill', 'mcp_server')),
    name   TEXT    NOT NULL,
    PRIMARY KEY (source, kind, name)
) STRICT, WITHOUT ROWID;

-- What the reader did not know.
CREATE TABLE unknowns (
    source        INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    level         TEXT    NOT NULL CHECK (level IN ('record_type', 'subtype', 'block_type', 'missing_field')),
    name          TEXT    NOT NULL,
    count         INTEGER NOT NULL,
    first_version TEXT    NOT NULL,
    PRIMARY KEY (source, level, name)
) STRICT, WITHOUT ROWID;

-- The versions of the agent that wrote a file.
CREATE TABLE source_versions (
    source  INTEGER NOT NULL REFERENCES sources (id) ON DELETE CASCADE,
    version TEXT    NOT NULL,
    PRIMARY KEY (source, version)
) STRICT, WITHOUT ROWID;
