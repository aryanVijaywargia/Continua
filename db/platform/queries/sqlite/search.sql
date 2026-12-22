-- name: IndexNewRows :exec
-- Add the traces and spans that the transaction inserted to fts_meta. A new row has a
-- rowid above every other row of its table, and fts_meta loses the row of each deleted
-- trace and span, so the new rows are those above the largest rowid that fts_meta holds
-- (for a trace, below the smallest, because its rowid is negated there).
-- CROSS JOIN makes SQLite find the new spans first. With the statistics of a large file it
-- would else read the spans of every trace.
-- The ORDER BY gives FTS5 ascending rowids. For a rowid below the last one it writes what
-- it holds in memory to the file first, which is one write and merge per new trace.
INSERT INTO fts_meta (rowid, kind, trace_rowid, span_rowid, name, status_message, ids)
SELECT -t.rowid, 'trace', t.rowid, NULL, t.name, NULL, concat_ws(' ', t.trace_id, t.user_id, sess.external_id)
FROM traces t
LEFT JOIN sessions sess ON sess.id = t.session_id
WHERE t.rowid > (SELECT COALESCE(-MIN(first.rowid), 0) FROM (SELECT rowid FROM fts_meta ORDER BY rowid LIMIT 1) AS first WHERE first.rowid < 0)
UNION ALL
SELECT s.rowid, 'span', t.rowid, s.rowid, s.name, s.status_message, s.span_id
FROM spans s
CROSS JOIN traces t ON t.id = s.trace_id
WHERE s.rowid > (SELECT COALESCE(MAX(last.rowid), 0) FROM (SELECT rowid FROM fts_meta ORDER BY rowid DESC LIMIT 1) AS last WHERE last.rowid > 0)
ORDER BY 1;
