-- A thread about an engine run goes with the trace of the run, also when no tool call read
-- it yet (#617). A run has one trace, and goes when the trace does.
DROP TRIGGER traces_ai_threads_delete;

CREATE TRIGGER traces_ai_threads_delete AFTER DELETE ON traces
BEGIN
    DELETE FROM ai_threads WHERE id IN (SELECT thread_id FROM ai_thread_sources WHERE source_id IN (OLD.id, OLD.engine_run_id));
END;
