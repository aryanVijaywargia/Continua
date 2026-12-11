-- Every kept batch was committed, so the restored columns describe it as completed at
-- the time it was claimed. The failed batches and River jobs that the up migration
-- deleted do not come back.
ALTER TABLE ingest_batches
    ADD COLUMN status TEXT NOT NULL DEFAULT 'completed',
    ADD COLUMN server_received_at TIMESTAMPTZ,
    ADD COLUMN processing_completed_at TIMESTAMPTZ,
    ADD COLUMN trace_count INTEGER DEFAULT 0,
    ADD COLUMN span_count INTEGER DEFAULT 0,
    ADD COLUMN event_count INTEGER DEFAULT 0,
    ADD COLUMN accepted_count INTEGER DEFAULT 0,
    ADD COLUMN rejected_count INTEGER DEFAULT 0,
    ADD COLUMN processing_started_at TIMESTAMPTZ,
    ADD COLUMN attempt_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN last_error_code TEXT,
    ADD COLUMN last_error_message TEXT,
    ADD COLUMN last_error_at TIMESTAMPTZ;

UPDATE ingest_batches SET server_received_at = created_at, processing_completed_at = created_at;

ALTER TABLE ingest_batches
    ALTER COLUMN status SET DEFAULT 'processing',
    ALTER COLUMN server_received_at SET DEFAULT NOW(),
    ALTER COLUMN server_received_at SET NOT NULL;

CREATE INDEX IF NOT EXISTS idx_ingest_batches_status ON ingest_batches(status);

CREATE INDEX IF NOT EXISTS idx_ingest_batches_failed_completed_at
    ON ingest_batches(processing_completed_at)
    WHERE status = 'failed';

CREATE TABLE IF NOT EXISTS ingest_batch_payloads (
    batch_id UUID PRIMARY KEY REFERENCES ingest_batches(id) ON DELETE CASCADE,
    payload_bytes BYTEA NOT NULL,
    compression TEXT NOT NULL DEFAULT 'gzip',
    content_type TEXT NOT NULL DEFAULT 'application/json',
    byte_size INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
