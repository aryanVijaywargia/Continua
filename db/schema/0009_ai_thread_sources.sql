-- The traces and sessions whose data a thread holds (#702): the one it is about, and each
-- one that a tool call of its runs read. The steps and the answers of a thread can quote
-- recorded payload text, so the thread goes when one of its sources does. The triggers
-- see every delete, also the one of a project.
CREATE TABLE ai_thread_sources (
    source_id TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES ai_threads (id) ON DELETE CASCADE,
    PRIMARY KEY (source_id, thread_id)
) STRICT, WITHOUT ROWID;

-- What the tool calls of an older thread read is not known here.
INSERT INTO ai_thread_sources (source_id, thread_id)
SELECT scope_id, id FROM ai_threads WHERE scope_id <> '';

CREATE INDEX idx_ai_thread_sources_thread ON ai_thread_sources (thread_id);

CREATE TRIGGER traces_ai_threads_delete AFTER DELETE ON traces
BEGIN
    DELETE FROM ai_threads WHERE id IN (SELECT thread_id FROM ai_thread_sources WHERE source_id = OLD.id);
END;

CREATE TRIGGER sessions_ai_threads_delete AFTER DELETE ON sessions
BEGIN
    DELETE FROM ai_threads WHERE id IN (SELECT thread_id FROM ai_thread_sources WHERE source_id = OLD.id);
END;
