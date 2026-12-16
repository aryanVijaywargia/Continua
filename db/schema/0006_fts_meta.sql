-- fts_meta: the keyword index of the trace search and the span search (#614), SQLite's
-- counterpart of the Postgres search_vector columns. One row for each trace (its name, and
-- in ids its trace_id, user_id and session external id) and one for each span (its name,
-- status message, and in ids its span_id). unicode61 folds case and diacritics, so "émile"
-- matches "Émile"; it has no stemmer, so "checkouts" does not match "checkout".
--
-- A span's row has the span's rowid and a trace's row the negated trace rowid, so the
-- triggers below find a row by its rowid: the UNINDEXED columns have no index. The
-- triggers write the index in the statement that writes the trace or span, so in the
-- same transaction, and the project-delete cascade deletes the rows of the traces and
-- spans it deletes. A trigger rewrites a row only when an indexed value changes: each
-- upsert of a trace or span sets the indexed columns, most often to the same values.

CREATE VIRTUAL TABLE fts_meta USING fts5(
    kind UNINDEXED, trace_rowid UNINDEXED, span_rowid UNINDEXED,
    name, status_message, ids,
    tokenize = 'unicode61 remove_diacritics 2'
);

INSERT INTO fts_meta (rowid, kind, trace_rowid, span_rowid, name, status_message, ids)
SELECT -t.rowid, 'trace', t.rowid, NULL, t.name, NULL, concat_ws(' ', t.trace_id, t.user_id, sess.external_id)
FROM traces t
LEFT JOIN sessions sess ON sess.id = t.session_id;

INSERT INTO fts_meta (rowid, kind, trace_rowid, span_rowid, name, status_message, ids)
SELECT s.rowid, 'span', t.rowid, s.rowid, s.name, s.status_message, s.span_id
FROM spans s
JOIN traces t ON t.id = s.trace_id;

CREATE TRIGGER traces_fts_insert AFTER INSERT ON traces
BEGIN
    INSERT INTO fts_meta (rowid, kind, trace_rowid, span_rowid, name, status_message, ids)
    VALUES (-NEW.rowid, 'trace', NEW.rowid, NULL, NEW.name, NULL,
            concat_ws(' ', NEW.trace_id, NEW.user_id, (SELECT external_id FROM sessions WHERE id = NEW.session_id)));
END;

CREATE TRIGGER traces_fts_update AFTER UPDATE OF name, user_id, session_id ON traces
WHEN NEW.name IS NOT OLD.name OR NEW.user_id IS NOT OLD.user_id OR NEW.session_id IS NOT OLD.session_id
BEGIN
    UPDATE fts_meta
    SET name = NEW.name,
        ids = concat_ws(' ', NEW.trace_id, NEW.user_id, (SELECT external_id FROM sessions WHERE id = NEW.session_id))
    WHERE rowid = -NEW.rowid;
END;

CREATE TRIGGER traces_fts_delete AFTER DELETE ON traces
BEGIN
    DELETE FROM fts_meta WHERE rowid = -OLD.rowid;
END;

CREATE TRIGGER spans_fts_insert AFTER INSERT ON spans
BEGIN
    INSERT INTO fts_meta (rowid, kind, trace_rowid, span_rowid, name, status_message, ids)
    VALUES (NEW.rowid, 'span', (SELECT rowid FROM traces WHERE id = NEW.trace_id), NEW.rowid,
            NEW.name, NEW.status_message, NEW.span_id);
END;

CREATE TRIGGER spans_fts_update AFTER UPDATE OF name, status_message ON spans
WHEN NEW.name IS NOT OLD.name OR NEW.status_message IS NOT OLD.status_message
BEGIN
    UPDATE fts_meta SET name = NEW.name, status_message = NEW.status_message WHERE rowid = NEW.rowid;
END;

CREATE TRIGGER spans_fts_delete AFTER DELETE ON spans
BEGIN
    DELETE FROM fts_meta WHERE rowid = OLD.rowid;
END;
