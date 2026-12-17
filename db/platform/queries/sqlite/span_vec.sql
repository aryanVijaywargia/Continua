-- The vector index of the semantic search (0009_span_vec.sql). The search itself is in
-- internal/store/sqlite/search.go.

-- name: GetVecState :one
SELECT * FROM span_vec_state WHERE project_id = ?;

-- name: CreateVecState :exec
INSERT INTO span_vec_state (project_id, model, dim, redacted, generation) VALUES (?, ?, ?, ?, ?);

-- name: DeleteVecState :exec
DELETE FROM span_vec_state WHERE project_id = ?;

-- name: DeleteSomeVecDocs :execrows
-- A project with a state has an index that started after the delete of the last one.
DELETE FROM span_vec_docs
WHERE doc_id IN (SELECT d.doc_id FROM span_vec_docs d WHERE d.project_id = sqlc.arg(project_id) LIMIT sqlc.arg(limit_count))
  AND NOT EXISTS (SELECT 1 FROM span_vec_state s WHERE s.project_id = span_vec_docs.project_id);

-- name: HasVecIndex :one
-- Whether the project has documents or a state, of any model.
SELECT CAST(EXISTS (SELECT 1 FROM span_vec_state s WHERE s.project_id = sqlc.arg(project_id))
    OR EXISTS (SELECT 1 FROM span_vec_docs d WHERE d.project_id = sqlc.arg(project_id)) AS INTEGER) AS has_index;

-- name: AdvanceVecState :execrows
UPDATE span_vec_state
SET spans_through = sqlc.arg(spans_through), traces_through = sqlc.arg(traces_through),
    rows_read = rows_read + sqlc.arg(rows_read), generation = generation + 1
WHERE project_id = sqlc.arg(project_id) AND generation = sqlc.arg(generation);

-- name: LastRowids :one
SELECT CAST(COALESCE((SELECT MAX(s.rowid) FROM spans s), 0) AS INTEGER) AS spans,
       CAST(COALESCE((SELECT MAX(t.rowid) FROM traces t), 0) AS INTEGER) AS traces;

-- name: ListStaleVecDocs :many
SELECT doc_id FROM span_vec_docs WHERE project_id = ? AND stale = 1 ORDER BY doc_id LIMIT ?;

-- name: ListNewVecSpans :many
-- The project's spans with a rowid in (after, through]. has_doc tells whether the span gets
-- a document.
SELECT CAST(s.rowid AS INTEGER) AS row_id, CAST(s.type IN ('llm', 'generation', 'tool', 'agent') OR s.status IN ('failed', 'error') AS INTEGER) AS has_doc
FROM spans s
WHERE s.rowid > CAST(sqlc.arg(after) AS INTEGER) AND s.rowid <= CAST(sqlc.arg(through) AS INTEGER) AND s.project_id = sqlc.arg(project_id)
ORDER BY s.rowid;

-- name: ListNewVecTraces :many
SELECT CAST(t.rowid AS INTEGER) AS row_id FROM traces t
WHERE t.rowid > CAST(sqlc.arg(after) AS INTEGER) AND t.rowid <= CAST(sqlc.arg(through) AS INTEGER) AND t.project_id = sqlc.arg(project_id)
ORDER BY t.rowid;

-- name: GetVecSpan :one
-- The text of a span's document. A span that gets no document is not found.
SELECT s.version, CAST(t.rowid AS INTEGER) AS trace_rowid, s.name, s.status_message, s.input, s.output,
       CAST(COALESCE(d.content_hash, '') AS TEXT) AS content_hash, CAST(COALESCE(d.skipped, 0) AS INTEGER) AS skipped
FROM spans s
JOIN traces t ON t.id = s.trace_id
LEFT JOIN span_vec_docs d ON d.doc_id = s.rowid
WHERE s.rowid = CAST(sqlc.arg(span_rowid) AS INTEGER) AND s.project_id = sqlc.arg(project_id)
  AND (s.type IN ('llm', 'generation', 'tool', 'agent') OR s.status IN ('failed', 'error'));

-- name: GetVecTrace :one
-- The text of a trace's document: its name and the message of its first failed span.
SELECT t.name,
       (SELECT s.status_message FROM spans s
        WHERE s.trace_id = t.id AND s.status IN ('failed', 'error') AND s.status_message IS NOT NULL
        ORDER BY s.start_time, s.rowid LIMIT 1) AS first_error,
       CAST(COALESCE(d.content_hash, '') AS TEXT) AS content_hash, CAST(COALESCE(d.skipped, 0) AS INTEGER) AS skipped
FROM traces t
LEFT JOIN span_vec_docs d ON d.doc_id = -t.rowid
WHERE t.rowid = CAST(sqlc.arg(trace_rowid) AS INTEGER) AND t.project_id = sqlc.arg(project_id);

-- name: PutVecDoc :exec
INSERT INTO span_vec_docs (doc_id, project_id, trace_rowid, content_hash, stale, skipped) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (doc_id) DO UPDATE SET content_hash = excluded.content_hash, stale = excluded.stale, skipped = excluded.skipped;

-- name: PutVec :exec
INSERT INTO span_vec (doc_id, embedding) VALUES (?, ?)
ON CONFLICT (doc_id) DO UPDATE SET embedding = excluded.embedding;

-- name: DeleteVec :exec
DELETE FROM span_vec WHERE doc_id = ?;

-- name: DeleteVecDoc :exec
DELETE FROM span_vec_docs WHERE doc_id = ?;

-- name: SpanVersion :one
SELECT s.version FROM spans s WHERE s.rowid = CAST(sqlc.arg(span_rowid) AS INTEGER);

-- name: CountVecDocs :one
SELECT COUNT(*) AS docs, CAST(COALESCE(SUM(stale), 0) AS INTEGER) AS stale,
       CAST(COALESCE(SUM(skipped), 0) AS INTEGER) AS skipped
FROM span_vec_docs WHERE project_id = ?;

-- name: CountProjectRows :one
SELECT CAST(COUNT(*) + COALESCE(SUM(total_spans), 0) AS INTEGER) AS row_count FROM traces WHERE project_id = ?;

-- name: SampleVecDocs :one
-- The share of the project's spans that get a document, and the mean bytes of document text
-- per span, over the spans of the project's 50 newest traces. max_text bounds each part of a
-- document.
SELECT CAST(COALESCE(AVG(has_doc), 0) AS REAL) AS docs_per_span,
       CAST(COALESCE(AVG(has_doc * doc_bytes), 0) AS REAL) AS bytes_per_span
FROM (
    SELECT CAST(s.type IN ('llm', 'generation', 'tool', 'agent') OR s.status IN ('failed', 'error') AS INTEGER) AS has_doc,
           CAST(min(length(CAST(s.name AS BLOB)), CAST(sqlc.arg(max_text) AS INTEGER))
               + min(COALESCE(length(CAST(s.status_message AS BLOB)), 0), CAST(sqlc.arg(max_text) AS INTEGER))
               + min(COALESCE(length(CAST(s.input AS BLOB)), 0), CAST(sqlc.arg(max_text) AS INTEGER))
               + min(COALESCE(length(CAST(s.output AS BLOB)), 0), CAST(sqlc.arg(max_text) AS INTEGER)) AS INTEGER) AS doc_bytes
    FROM spans s
    WHERE s.trace_id IN (
        SELECT t.id FROM traces t WHERE t.project_id = sqlc.arg(project_id)
        ORDER BY COALESCE(t.start_time, t.server_received_at) DESC, t.id DESC LIMIT 50)
    LIMIT 1000
) AS sample;
