-- name: ClaimBatch :one
-- Claims batch_key for the project and returns the new batch's id. It returns no row
-- (sql.ErrNoRows) when another batch holds the key: SQLite has no xmax to tell an insert
-- from an update, so GetBatch then reads that batch. Writes are serialized, so that
-- batch has committed.
INSERT INTO ingest_batches (id, project_id, batch_key, payload_hash, created_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (project_id, batch_key) DO NOTHING
RETURNING id;

-- name: GetBatch :one
SELECT id, payload_hash FROM ingest_batches WHERE project_id = ? AND batch_key = ?;
