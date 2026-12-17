-- Payload retention (#684). engine_payloads is content-addressed, so its rows stay when
-- the runs that used them go. The owner of the engine deletes each row that no run, step
-- or gate references (internal/engine/journal, DeleteUnreferencedPayloads).

-- One index for each column that can reference a payload, on the SHA-256 of the
-- reference, so that retention looks each payload up and reads no other row while the
-- journal's writes wait. A reference to an inline value has no SHA-256 and no entry. A
-- fork's overrides hold a list of references: their index holds only the runs that have
-- overrides. A column that comes to hold a reference needs an index here too.
CREATE INDEX idx_engine_steps_input_sha256 ON engine_steps (json_extract(input_ref, '$.sha256'))
    WHERE json_extract(input_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_steps_effective_input_sha256 ON engine_steps (json_extract(effective_input_ref, '$.sha256'))
    WHERE json_extract(effective_input_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_steps_output_sha256 ON engine_steps (json_extract(output_ref, '$.sha256'))
    WHERE json_extract(output_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_gates_input_sha256 ON engine_gates (json_extract(input_ref, '$.sha256'))
    WHERE json_extract(input_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_gates_edited_input_sha256 ON engine_gates (json_extract(edited_input_ref, '$.sha256'))
    WHERE json_extract(edited_input_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_gates_supplied_output_sha256 ON engine_gates (json_extract(supplied_output_ref, '$.sha256'))
    WHERE json_extract(supplied_output_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_runs_tool_catalog_sha256 ON engine_runs (json_extract(tool_catalog_ref, '$.sha256'))
    WHERE json_extract(tool_catalog_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_runs_output_sha256 ON engine_runs (json_extract(output_ref, '$.sha256'))
    WHERE json_extract(output_ref, '$.sha256') IS NOT NULL;
CREATE INDEX idx_engine_runs_overrides ON engine_runs (id) WHERE overrides IS NOT NULL;

-- An AI thread that read a run can quote its payloads, so it goes with the run, as it
-- goes with a trace or a session (db/schema/0009). This covers a delete of a run that
-- keeps its trace.
CREATE TRIGGER engine_runs_ai_threads_delete AFTER DELETE ON engine_runs
BEGIN
    DELETE FROM ai_threads WHERE id IN (SELECT thread_id FROM ai_thread_sources WHERE source_id = OLD.id);
END;
