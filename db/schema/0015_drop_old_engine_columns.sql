-- The old engine for workflows wrote these columns, and it ran only on Postgres, so every
-- row has NULL in them (#611). engine_run_id stays: the journal of the engine sets it. A
-- column in an index cannot be dropped, so the indexes go first.
DROP INDEX idx_traces_engine_parent_run_id_project;
DROP INDEX idx_traces_engine_root_run_id_project;
DROP INDEX idx_traces_engine_child_key_project;
DROP INDEX idx_traces_engine_child_depth_project;
DROP INDEX idx_traces_engine_instance_key_project;
DROP INDEX idx_traces_engine_definition_name_project;
DROP INDEX idx_traces_engine_definition_version_project;
DROP INDEX idx_traces_engine_run_status_project;
DROP INDEX idx_traces_engine_projection_state_project;
DROP INDEX idx_traces_engine_projection_pending;

ALTER TABLE traces DROP COLUMN engine_parent_run_id;
ALTER TABLE traces DROP COLUMN engine_root_run_id;
ALTER TABLE traces DROP COLUMN engine_child_key;
ALTER TABLE traces DROP COLUMN engine_child_depth;
ALTER TABLE traces DROP COLUMN engine_instance_key;
ALTER TABLE traces DROP COLUMN engine_definition_name;
ALTER TABLE traces DROP COLUMN engine_definition_version;
ALTER TABLE traces DROP COLUMN engine_run_status;
ALTER TABLE traces DROP COLUMN engine_custom_status;
ALTER TABLE traces DROP COLUMN engine_wait_state;
ALTER TABLE traces DROP COLUMN engine_pending_activity_tasks;
ALTER TABLE traces DROP COLUMN engine_pending_inbox_items;
ALTER TABLE traces DROP COLUMN engine_projection_state;
ALTER TABLE traces DROP COLUMN engine_latest_history_id;
ALTER TABLE traces DROP COLUMN engine_last_projected_history_id;
ALTER TABLE traces DROP COLUMN engine_projection_updated_at;
