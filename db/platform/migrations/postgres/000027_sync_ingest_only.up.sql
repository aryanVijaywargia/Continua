-- Ingest is synchronous only (#442). POST /v1/ingest answers after the batch commits,
-- and ingest_batches keeps one row for each committed batch_key, so a resent batch
-- gets the duplicate result. The async payload table, the batch status columns and the
-- async River jobs go.
--
-- An older server answered 202 to an async batch before it ingested the batch, and
-- kept the batch in ingest_batch_payloads until a River worker ingested it. After this
-- migration no worker ingests such a batch, and dropping the table would lose data the
-- server acknowledged. So the server refuses to migrate while any batch that is not
-- failed still has a payload, and names those batches. It checks in Go before it runs
-- any migration (store.checkSyncIngestUpgrade), so the version does not change.
-- The check below is a backstop for a batch that an older server accepts during the
-- upgrade. It first locks both tables in the order that the older server writes them,
-- so it waits for an accept transaction that is still open and then sees its batch.
-- Without the lock, the check missed an uncommitted batch, DROP TABLE waited for the
-- commit, and the acknowledged payload was dropped. A refusal here leaves version 27
-- dirty, and the fix starts with `continua migrate force 26`.
--
-- To finish the batches, start the previous release until GET /v1/ingest/batches/{id}
-- reports each batch completed or failed, then start this release again. A batch whose
-- River job ran out of attempts stays queued (#310): re-queue its job first, before
-- this release migrates, with the SQL in docs-site/guides/self-hosting.mdx ("Upgrade with async
-- batches still pending"). To discard a batch instead, delete its ingest_batches row.
--
-- A failed async batch stored nothing: its payload was kept only until the cleanup
-- job deleted it. Its row goes too, so a client can resend the batch with the same
-- batch_key, the same as for a batch rejected with 400 (#379).
LOCK TABLE ingest_batches, ingest_batch_payloads IN ACCESS EXCLUSIVE MODE;

DO $$
DECLARE
    pending_count INTEGER;
    pending_rows TEXT;
    overflow_suffix TEXT := '';
BEGIN
    SELECT COUNT(*)
    INTO pending_count
    FROM ingest_batch_payloads AS p
    JOIN ingest_batches AS b ON b.id = p.batch_id
    WHERE b.status <> 'failed';

    IF pending_count > 0 THEN
        SELECT string_agg(format('batch_id=%s batch_key=%s', id, batch_key), ', ' ORDER BY server_received_at, id)
        INTO pending_rows
        FROM (
            SELECT b.id, b.batch_key, b.server_received_at
            FROM ingest_batch_payloads AS p
            JOIN ingest_batches AS b ON b.id = p.batch_id
            WHERE b.status <> 'failed'
            ORDER BY b.server_received_at, b.id
            LIMIT 10
        ) AS pending;

        IF pending_count > 10 THEN
            overflow_suffix := format(' (and %s more)', pending_count - 10);
        END IF;

        RAISE EXCEPTION '%', format(
            '%s async ingest batches are accepted with 202 and not ingested yet: %s%s. '
            'Run `continua migrate force 26`, then start the previous release until each batch '
            'is completed or failed, then start this release again. If a batch stays queued, '
            're-queue its River job first: see "Upgrade with async batches still pending" in '
            'the self-hosting guide. To discard a batch instead, delete its ingest_batches row',
            pending_count,
            pending_rows,
            overflow_suffix
        );
    END IF;
END $$;

DELETE FROM ingest_batches WHERE status = 'failed';

DROP TABLE ingest_batch_payloads;

-- Dropping status and processing_completed_at drops idx_ingest_batches_status and
-- idx_ingest_batches_failed_completed_at with them.
ALTER TABLE ingest_batches
    DROP COLUMN status,
    DROP COLUMN server_received_at,
    DROP COLUMN processing_started_at,
    DROP COLUMN processing_completed_at,
    DROP COLUMN trace_count,
    DROP COLUMN span_count,
    DROP COLUMN event_count,
    DROP COLUMN accepted_count,
    DROP COLUMN rejected_count,
    DROP COLUMN attempt_count,
    DROP COLUMN last_error_code,
    DROP COLUMN last_error_message,
    DROP COLUMN last_error_at;

DELETE FROM river_job WHERE kind IN ('ingest_batch', 'ingest_payload_cleanup');
