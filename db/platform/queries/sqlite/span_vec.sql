-- The vector index of the semantic search (0010_span_vec.sql). The search itself is in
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
SET spans_through = sqlc.arg(spans_through), spans_gap_from = sqlc.arg(spans_gap_from), spans_gap_to = sqlc.arg(spans_gap_to),
    traces_through = sqlc.arg(traces_through), traces_gap_from = sqlc.arg(traces_gap_from), traces_gap_to = sqlc.arg(traces_gap_to),
    rows_read = rows_read + sqlc.arg(rows_read), generation = generation + 1
WHERE project_id = sqlc.arg(project_id) AND generation = sqlc.arg(generation);

-- name: LastRowids :one
SELECT CAST(COALESCE((SELECT MAX(s.rowid) FROM spans s), 0) AS INTEGER) AS spans,
       CAST(COALESCE((SELECT MAX(t.rowid) FROM traces t), 0) AS INTEGER) AS traces;

-- name: ListStaleVecDocs :many
-- Newest spans first, then traces. A span that runs, so has no end_time, and was written after quiet_since waits.
-- One that gets no document does not wait: the index deletes what the trigger made.
SELECT d.doc_id FROM span_vec_docs d
LEFT JOIN spans s ON s.rowid = d.doc_id
WHERE d.project_id = sqlc.arg(project_id) AND d.stale = 1
  AND (COALESCE(s.status, '') <> 'running' OR s.end_time IS NOT NULL OR s.type NOT IN ('llm', 'generation', 'tool', 'agent')
       OR s.updated_at <= CAST(sqlc.arg(quiet_since) AS INTEGER))
ORDER BY d.doc_id DESC LIMIT sqlc.arg(limit_count);

-- name: PutWaitingVecDoc :exec
-- Marks the document of a span that waits as stale, so that the index comes back to it.
INSERT INTO span_vec_docs (doc_id, project_id, trace_rowid, stale)
SELECT s.rowid, s.project_id, t.rowid, 1 FROM spans s JOIN traces t ON t.id = s.trace_id
WHERE s.rowid = CAST(sqlc.arg(span_rowid) AS INTEGER)
ON CONFLICT (doc_id) DO UPDATE SET stale = 1;

-- name: ListNewVecSpans :many
-- The project's spans with a rowid in (after, through]. has_doc tells whether the span gets
-- a document, and waits whether it runs, without an end_time, and was written after quiet_since. updated_at comes
-- after the payloads in a row, so the CASE reads it, and with it the payloads, only for a
-- running span.
SELECT CAST(s.rowid AS INTEGER) AS row_id, CAST(s.type IN ('llm', 'generation', 'tool', 'agent') OR s.status IN ('failed', 'error') AS INTEGER) AS has_doc,
       CAST(CASE WHEN s.status = 'running' AND s.end_time IS NULL THEN s.updated_at > CAST(sqlc.arg(quiet_since) AS INTEGER) ELSE 0 END AS INTEGER) AS waits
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
-- A document without a hash is one that the index has not read, such as that of a span that runs.
SELECT CAST(COALESCE(SUM(content_hash <> ''), 0) AS INTEGER) AS docs, CAST(COALESCE(SUM(stale), 0) AS INTEGER) AS stale,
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
