-- The traces and sessions whose data a thread holds (#702), as db/schema holds them on
-- SQLite. Engine retention keeps the trace and purges its detail, so it counts as a
-- delete here.
CREATE TABLE ai_thread_sources (
    source_id TEXT NOT NULL,
    thread_id UUID NOT NULL REFERENCES ai_threads (id) ON DELETE CASCADE,
    PRIMARY KEY (source_id, thread_id)
);

-- What the tool calls of an older thread read is not known here.
INSERT INTO ai_thread_sources (source_id, thread_id)
SELECT scope_id, id FROM ai_threads WHERE scope_id <> '';

CREATE INDEX idx_ai_thread_sources_thread ON ai_thread_sources (thread_id);

CREATE FUNCTION delete_ai_threads_of_source() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM public.ai_threads
    WHERE id IN (SELECT thread_id FROM public.ai_thread_sources WHERE source_id = OLD.id::text);
    RETURN NULL;
END $$;

CREATE TRIGGER traces_ai_threads_delete AFTER DELETE ON traces
FOR EACH ROW EXECUTE FUNCTION delete_ai_threads_of_source();

CREATE TRIGGER traces_ai_threads_purge AFTER UPDATE OF engine_projection_state ON traces
FOR EACH ROW
WHEN (NEW.engine_projection_state IN ('summary_only', 'journal_expired')
      AND NEW.engine_projection_state IS DISTINCT FROM OLD.engine_projection_state)
EXECUTE FUNCTION delete_ai_threads_of_source();

CREATE TRIGGER sessions_ai_threads_delete AFTER DELETE ON sessions
FOR EACH ROW EXECUTE FUNCTION delete_ai_threads_of_source();
