-- fts_payload: the keyword index of the payload text of spans, for a span search with
-- in_payloads (#624). Nothing writes it until the first such search in a project: the
-- search then indexes the project's spans in batches, each in its own write transaction,
-- outside the ingest transaction. A project that redacts secrets and personal data has its
-- text redacted before it goes into the index, so no search can match a hidden value.
--
-- The table is contentless, so it holds the index of the words and not the text, and
-- contentless_delete lets a row go. detail=none keeps only which rows have a word, not
-- where: with the positions, the index of 100,000 spans was several times larger, and its
-- merges took a minute. A row has the rowid of its span. It has the first bytes of the
-- span's input and output (store.MaxPayloadText each).

CREATE VIRTUAL TABLE fts_payload USING fts5(
    text,
    content = '',
    contentless_delete = 1,
    detail = none,
    tokenize = 'unicode61 remove_diacritics 2'
);

-- FTS5 merges its segments as a write adds them, and with this much text one merge can hold
-- the write lock for seconds. The catch-up merges a bounded number of pages after each
-- batch instead (internal/store/sqlite/payload.go).
INSERT INTO fts_payload (fts_payload, rank) VALUES ('automerge', 0);
INSERT INTO fts_payload (fts_payload, rank) VALUES ('crisismerge', 1000);

-- One row for each project with an index. A search whose redaction differs from the row's
-- starts the index again.
CREATE TABLE fts_payload_state (
    project_id    TEXT    NOT NULL PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    redacted      INTEGER NOT NULL,
    -- The index has read every span up to this rowid, and rows_read of them are the
    -- project's, with text or without.
    spans_through INTEGER NOT NULL DEFAULT 0,
    rows_read     INTEGER NOT NULL DEFAULT 0
) STRICT;

-- One row for each span in fts_payload, and for each span that the index has to read
-- again: stale marks a span whose payload changed after the index read it. Its row of
-- fts_payload is gone until then.
CREATE TABLE fts_payload_docs (
    span_rowid INTEGER PRIMARY KEY,
    project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    stale      INTEGER NOT NULL DEFAULT 0
) STRICT;

-- For the changed spans of a project, and for the delete of its documents.
CREATE INDEX idx_fts_payload_docs_project ON fts_payload_docs (project_id, stale);

-- The text goes with its document, also when a project delete cascades to the documents.
CREATE TRIGGER fts_payload_docs_delete AFTER DELETE ON fts_payload_docs
WHEN OLD.stale = 0
BEGIN
    DELETE FROM fts_payload WHERE rowid = OLD.span_rowid;
END;

CREATE TRIGGER fts_payload_docs_stale AFTER UPDATE OF stale ON fts_payload_docs
WHEN NEW.stale = 1 AND OLD.stale = 0
BEGIN
    DELETE FROM fts_payload WHERE rowid = OLD.span_rowid;
END;

-- A span that the index has read gets read again when its payload changes. One that had
-- no text then gets a document now.
CREATE TRIGGER spans_payload_update AFTER UPDATE OF input, output ON spans
WHEN EXISTS (SELECT 1 FROM fts_payload_state WHERE project_id = NEW.project_id)
    AND (NEW.input IS NOT OLD.input OR NEW.output IS NOT OLD.output)
BEGIN
    INSERT INTO fts_payload_docs (span_rowid, project_id, stale)
    SELECT NEW.rowid, NEW.project_id, 1 FROM fts_payload_state
    WHERE project_id = NEW.project_id AND NEW.rowid <= spans_through
    ON CONFLICT (span_rowid) DO UPDATE SET stale = 1;
END;

-- A new row takes the rowid after the largest one, so after a delete at the end of the
-- table it can have a rowid that an index has read. The cursors move back to the new end.
-- Without an index anywhere in the file, a delete only finds two empty tables.
CREATE TRIGGER spans_payload_delete AFTER DELETE ON spans
WHEN EXISTS (SELECT 1 FROM fts_payload_state) OR EXISTS (SELECT 1 FROM fts_payload_docs)
BEGIN
    DELETE FROM fts_payload_docs WHERE span_rowid = OLD.rowid;
    UPDATE fts_payload_state SET rows_read = rows_read - 1
    WHERE project_id = OLD.project_id AND OLD.rowid <= spans_through;
    UPDATE fts_payload_state
    SET spans_through = min(spans_through, (SELECT COALESCE(MAX(rowid), 0) FROM spans))
    WHERE OLD.rowid > (SELECT COALESCE(MAX(rowid), 0) FROM spans);
END;
