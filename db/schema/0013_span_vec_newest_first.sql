-- The vector index reads the newest rows first (#720). When it is up to date and new rows
-- come, they become its gap, which it reads from the end down. Rows that come before the gap
-- is closed are after spans_through or traces_through, as before. So the index has not read
-- the rows after through, and those above gap_from up to gap_to. An index from before this
-- migration has no gap.
ALTER TABLE span_vec_state ADD COLUMN spans_gap_from  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE span_vec_state ADD COLUMN spans_gap_to    INTEGER NOT NULL DEFAULT 0;
ALTER TABLE span_vec_state ADD COLUMN traces_gap_from INTEGER NOT NULL DEFAULT 0;
ALTER TABLE span_vec_state ADD COLUMN traces_gap_to   INTEGER NOT NULL DEFAULT 0;

-- As in 0010_span_vec.sql, with the end of the gap, which moves back too. A row that the
-- index has read no longer counts in rows_read. A row that a batch out at the model holds
-- would count when the index saves the batch, so each deleted row of the project changes the
-- generation, and the index reads that batch again.
DROP TRIGGER spans_vec_delete;
CREATE TRIGGER spans_vec_delete AFTER DELETE ON spans
WHEN EXISTS (SELECT 1 FROM span_vec_state)
BEGIN
    DELETE FROM span_vec_docs WHERE doc_id = OLD.rowid;
    UPDATE span_vec_state
    SET rows_read = rows_read - (OLD.rowid <= spans_through AND NOT (OLD.rowid > spans_gap_from AND OLD.rowid <= spans_gap_to)),
        generation = generation + 1
    WHERE project_id = OLD.project_id;
    UPDATE span_vec_state
    SET spans_through = min(spans_through, (SELECT COALESCE(MAX(rowid), 0) FROM spans)),
        spans_gap_to = min(spans_gap_to, (SELECT COALESCE(MAX(rowid), 0) FROM spans)), generation = generation + 1
    WHERE OLD.rowid > (SELECT COALESCE(MAX(rowid), 0) FROM spans);
END;

DROP TRIGGER traces_vec_delete;
CREATE TRIGGER traces_vec_delete AFTER DELETE ON traces
WHEN EXISTS (SELECT 1 FROM span_vec_state)
BEGIN
    DELETE FROM span_vec_docs WHERE doc_id = -OLD.rowid;
    UPDATE span_vec_state
    SET rows_read = rows_read - (OLD.rowid <= traces_through AND NOT (OLD.rowid > traces_gap_from AND OLD.rowid <= traces_gap_to)),
        generation = generation + 1
    WHERE project_id = OLD.project_id;
    UPDATE span_vec_state
    SET traces_through = min(traces_through, (SELECT COALESCE(MAX(rowid), 0) FROM traces)),
        traces_gap_to = min(traces_gap_to, (SELECT COALESCE(MAX(rowid), 0) FROM traces)), generation = generation + 1
    WHERE OLD.rowid > (SELECT COALESCE(MAX(rowid), 0) FROM traces);
END;
