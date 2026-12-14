-- A batch_key resent with other records was answered `duplicate`, and the new records
-- were dropped without a word (#379). ingest_batches now keeps the SHA-256 of each
-- batch, so ingest can answer a changed batch with 409 batch_key_conflict and keep
-- `duplicate` for a resend of the same batch. A batch stored before this migration has
-- no hash (NULL): a resend of its key stays a duplicate, as before.
ALTER TABLE ingest_batches ADD COLUMN payload_hash TEXT;
