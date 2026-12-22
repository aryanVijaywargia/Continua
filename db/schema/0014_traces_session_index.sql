-- The traces of a session (#770). The delete of a session clears the session of its traces,
-- and with no index that starts with session_id SQLite read an index entry of every trace in
-- the file for each deleted session. idx_traces_project_session helped only with statistics
-- of a large file, which a server that made the file does not have yet.
CREATE INDEX idx_traces_session ON traces (session_id) WHERE session_id IS NOT NULL;
