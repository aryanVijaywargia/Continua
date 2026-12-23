-- How the agent saw a skill of its list: 1 with its description, 0 with only its name. NULL is for a
-- skill that it had in another way, for an MCP server, and for a file that is not there to read again.
ALTER TABLE listed_extensions ADD COLUMN described INTEGER CHECK (described IN (0, 1));
