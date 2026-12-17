-- The trace lists and the projects list order and pick traces by
-- COALESCE(start_time, server_received_at). No index matched that key, so each read
-- scanned and sorted every trace of the project (#319, #704). SQLite has the same
-- index as idx_traces_project_time.
CREATE INDEX IF NOT EXISTS idx_traces_project_sort_time
    ON traces (project_id, (COALESCE(start_time, server_received_at)) DESC, id DESC);
