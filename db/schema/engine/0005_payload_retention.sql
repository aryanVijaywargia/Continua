-- Payload retention (#684). engine_payloads is content-addressed, so its rows stay when
-- the runs that used them go. The owner of the engine deletes each row that no run, step
-- or gate references (internal/engine/journal, DeleteUnreferencedPayloads).

-- An AI thread that read a run can quote its payloads, so it goes with the run, as it
-- goes with a trace or a session (db/schema/0009). This covers a delete of a run that
-- keeps its trace.
CREATE TRIGGER engine_runs_ai_threads_delete AFTER DELETE ON engine_runs
BEGIN
    DELETE FROM ai_threads WHERE id IN (SELECT thread_id FROM ai_thread_sources WHERE source_id = OLD.id);
END;
