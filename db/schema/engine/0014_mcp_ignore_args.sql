-- Whether the MCP calls of the run are keyed without the ignore_args of its policy (#753). All the
-- steps of a run have one kind of argument hash: an agent that starts again must find each write that
-- ran before. NULL until the first MCP call of the run, which decides: 1 when its caller counts and
-- holds its calls by the same key, and 0 for a caller from before this version. The runs that are
-- here already have hashes of all the arguments.
ALTER TABLE engine_runs ADD COLUMN mcp_ignore_args INTEGER CHECK (mcp_ignore_args IN (0, 1));
UPDATE engine_runs SET mcp_ignore_args = 0;
