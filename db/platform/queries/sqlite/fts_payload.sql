-- The index of payload text (0012_fts_payload.sql). The search itself is in
-- internal/store/sqlite/search.go.

-- name: GetPayloadState :one
SELECT * FROM fts_payload_state WHERE project_id = ?;

-- name: CreatePayloadState :exec
INSERT INTO fts_payload_state (project_id, redacted) VALUES (?, ?) ON CONFLICT (project_id) DO NOTHING;

-- name: DeletePayloadState :exec
DELETE FROM fts_payload_state WHERE project_id = ?;

-- name: DeleteSomePayloadDocs :execrows
-- The documents of a project without a state: those of an index that went.
DELETE FROM fts_payload_docs
WHERE span_rowid IN (
    SELECT d.span_rowid FROM fts_payload_docs d WHERE d.project_id = sqlc.arg(project_id) LIMIT sqlc.arg(limit_count)
) AND NOT EXISTS (SELECT 1 FROM fts_payload_state s WHERE s.project_id = fts_payload_docs.project_id);

-- name: LastSpanRowid :one
SELECT CAST(COALESCE((SELECT MAX(rowid) FROM spans), 0) AS INTEGER) AS last_rowid;

-- name: ListStalePayloadSpans :many
SELECT CAST(s.rowid AS INTEGER) AS row_id, s.input, s.output
FROM fts_payload_docs d
JOIN spans s ON s.rowid = d.span_rowid
WHERE d.project_id = ? AND d.stale = 1
ORDER BY d.span_rowid
LIMIT ?;

-- name: ListNewPayloadSpans :many
-- The project's spans with a rowid in (after, through].
SELECT CAST(s.rowid AS INTEGER) AS row_id, s.input, s.output
FROM spans s
WHERE s.rowid > CAST(sqlc.arg(after) AS INTEGER) AND s.rowid <= CAST(sqlc.arg(through) AS INTEGER) AND s.project_id = sqlc.arg(project_id)
ORDER BY s.rowid;

-- name: PutPayloadText :exec
INSERT OR REPLACE INTO fts_payload (rowid, text) SELECT CAST(sqlc.arg(span_rowid) AS INTEGER), CAST(sqlc.arg(text) AS TEXT);

-- name: PutPayloadDoc :exec
INSERT INTO fts_payload_docs (span_rowid, project_id) VALUES (?, ?)
ON CONFLICT (span_rowid) DO UPDATE SET stale = 0;

-- name: DeletePayloadDoc :exec
DELETE FROM fts_payload_docs WHERE span_rowid = ?;

-- name: AdvancePayloadState :exec
UPDATE fts_payload_state
SET spans_through = sqlc.arg(spans_through), rows_read = rows_read + sqlc.arg(rows_read)
WHERE project_id = sqlc.arg(project_id);

-- name: CountStalePayloadDocs :one
SELECT COUNT(*) FROM fts_payload_docs WHERE project_id = ? AND stale = 1;

-- name: CountProjectSpans :one
SELECT CAST(COALESCE(SUM(total_spans), 0) AS INTEGER) AS span_count FROM traces WHERE project_id = ?;
