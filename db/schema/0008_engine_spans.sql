-- 1 for a span that the engine journal wrote for one of its steps (#455,
-- internal/engine/journal). Ingest leaves such a span as it is: an agent that also
-- exports its own traces can send a span with the same id. The mark is here, and not in a
-- lookup of engine_steps, because ingest runs no query on the engine tables, which most
-- files do not have. Postgres has no such column: the journal is only in SQLite.
ALTER TABLE spans ADD COLUMN engine_owned INTEGER NOT NULL DEFAULT 0;
