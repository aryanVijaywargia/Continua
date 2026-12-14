-- ingest_batches keeps the SHA-256 of each batch, hex-encoded, so ingest can answer a
-- batch_key resent with other records with 409 batch_key_conflict, where it used to
-- answer `duplicate` and drop the new records (#379). A batch stored before this
-- migration has no hash (NULL): a resend of its key stays a duplicate, as before.
-- Postgres migration 000029 adds the same column.
ALTER TABLE ingest_batches ADD COLUMN payload_hash TEXT;
