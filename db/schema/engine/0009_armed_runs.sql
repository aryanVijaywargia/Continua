-- Armed runs (#592). A fork or replay run is armed until a caller binds to it. While one is
-- armed, each write of an executor that has no fixed run looks for it, and "arm the next run"
-- finds it by its capture group. Only the armed runs are in the index.
CREATE INDEX idx_engine_runs_armed ON engine_runs (project_id, capture_group) WHERE status = 'armed';
