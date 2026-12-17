-- The vector index of the semantic search (#618). Nothing writes it until the first
-- semantic query of a project: internal/ai/semantic then embeds the project's documents
-- in small batches, outside the ingest transaction. The tables hold vectors and ids, never
-- text. A document is one LLM, tool, agent or failed span, or one trace. As in fts_meta,
-- its doc_id is the span's rowid or the negated trace rowid.

-- One row for each project with an index. A query whose embedding model, dimension or
-- redaction differs from the row's starts the index again. generation changes with each
-- write that moves a cursor, and when a rowid that a batch read may name another row, so
-- the index saves only a batch whose reads still hold.
CREATE TABLE span_vec_state (
    project_id     TEXT    NOT NULL PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    model          TEXT    NOT NULL,
    dim            INTEGER NOT NULL,
    redacted       INTEGER NOT NULL,
    -- The index has read every span and every trace up to these rowids.
    spans_through  INTEGER NOT NULL DEFAULT 0,
    traces_through INTEGER NOT NULL DEFAULT 0,
    -- How many of the project's spans and traces those were, with a document or without.
    rows_read      INTEGER NOT NULL DEFAULT 0,
    generation     INTEGER NOT NULL
) STRICT;

-- stale marks a document whose row changed after the index was created, also before the
-- index read the row: the index embeds it when content_hash, the hash of its text, differs.
-- skipped marks a document without a vector, because the model refused its text.
CREATE TABLE span_vec_docs (
    doc_id       INTEGER PRIMARY KEY,
    project_id   TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    trace_rowid  INTEGER NOT NULL,
    content_hash TEXT    NOT NULL DEFAULT '',
    stale        INTEGER NOT NULL DEFAULT 0,
    skipped      INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX idx_span_vec_docs_trace ON span_vec_docs (project_id, trace_rowid);
CREATE INDEX idx_span_vec_docs_stale ON span_vec_docs (project_id) WHERE stale = 1;

-- The vectors, as little-endian float32. This is an ordinary table that sqlite-vec's
-- vec_distance_cosine reads, not a vec0 table. A search must rank every trace by its
-- nearest document, and vec0 returns at most 4,096 documents, which can all be of a few
-- traces. Over 100,000 vectors of 768 dimensions both answer in 0.2 s. A delete of 10,000
-- takes 0.06 s here and 1.9 s in vec0, and a batch of 100 holds the write lock for 14 ms
-- here and 54 ms there. vec0 takes about a quarter less disk.
CREATE TABLE span_vec (
    doc_id    INTEGER PRIMARY KEY REFERENCES span_vec_docs (doc_id) ON DELETE CASCADE,
    embedding BLOB    NOT NULL
) STRICT;

CREATE TRIGGER spans_vec_update AFTER UPDATE OF name, type, status, status_message, input, output ON spans
WHEN EXISTS (SELECT 1 FROM span_vec_state WHERE project_id = NEW.project_id)
    AND (NEW.name IS NOT OLD.name OR NEW.type IS NOT OLD.type OR NEW.status IS NOT OLD.status
        OR NEW.status_message IS NOT OLD.status_message OR NEW.input IS NOT OLD.input OR NEW.output IS NOT OLD.output)
BEGIN
    INSERT INTO span_vec_docs (doc_id, project_id, trace_rowid, stale)
    SELECT NEW.rowid, NEW.project_id, t.rowid, 1 FROM traces t WHERE t.id = NEW.trace_id
    ON CONFLICT (doc_id) DO UPDATE SET stale = 1;
END;

-- A trace's document holds its name and the message of its first failed span.
CREATE TRIGGER spans_vec_error_update AFTER UPDATE OF status_message, start_time ON spans
WHEN NEW.status IN ('failed', 'error')
    AND (NEW.status_message IS NOT OLD.status_message OR NEW.start_time IS NOT OLD.start_time)
    AND EXISTS (SELECT 1 FROM span_vec_state WHERE project_id = NEW.project_id)
BEGIN
    INSERT INTO span_vec_docs (doc_id, project_id, trace_rowid, stale)
    SELECT -t.rowid, NEW.project_id, t.rowid, 1 FROM traces t WHERE t.id = NEW.trace_id
    ON CONFLICT (doc_id) DO UPDATE SET stale = 1;
END;

CREATE TRIGGER traces_vec_update AFTER UPDATE OF name, failed_spans ON traces
WHEN (NEW.name IS NOT OLD.name OR NEW.failed_spans IS NOT OLD.failed_spans)
    AND EXISTS (SELECT 1 FROM span_vec_state WHERE project_id = NEW.project_id)
BEGIN
    INSERT INTO span_vec_docs (doc_id, project_id, trace_rowid, stale) VALUES (-NEW.rowid, NEW.project_id, NEW.rowid, 1)
    ON CONFLICT (doc_id) DO UPDATE SET stale = 1;
END;

-- A new row takes the rowid after the largest one, so after a delete at the end of a table
-- it can have a rowid that an index has read. The cursors move back to the new end.
CREATE TRIGGER spans_vec_delete AFTER DELETE ON spans
WHEN EXISTS (SELECT 1 FROM span_vec_state)
BEGIN
    DELETE FROM span_vec_docs WHERE doc_id = OLD.rowid;
    UPDATE span_vec_state
    SET spans_through = min(spans_through, (SELECT COALESCE(MAX(rowid), 0) FROM spans)), generation = generation + 1
    WHERE OLD.rowid > (SELECT COALESCE(MAX(rowid), 0) FROM spans);
END;

CREATE TRIGGER traces_vec_delete AFTER DELETE ON traces
WHEN EXISTS (SELECT 1 FROM span_vec_state)
BEGIN
    DELETE FROM span_vec_docs WHERE doc_id = -OLD.rowid;
    UPDATE span_vec_state
    SET traces_through = min(traces_through, (SELECT COALESCE(MAX(rowid), 0) FROM traces)), generation = generation + 1
    WHERE OLD.rowid > (SELECT COALESCE(MAX(rowid), 0) FROM traces);
END;
