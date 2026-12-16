-- name: ClaimBatch :one
-- Claims batch_key for the project, or returns the batch that already holds it, with
-- its payload hash. inserted is false for a duplicate. A concurrent claim of the same
-- key waits for the first claim's transaction, and gets the duplicate only if that
-- transaction commits.
INSERT INTO ingest_batches (project_id, batch_key, payload_hash)
VALUES ($1, $2, $3)
ON CONFLICT (project_id, batch_key) DO UPDATE
SET batch_key = EXCLUDED.batch_key
RETURNING id, (xmax = 0) AS inserted, payload_hash;
