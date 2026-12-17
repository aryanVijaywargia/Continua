-- name: PutPayload :exec
-- A payload with the same hash has the same bytes: the first one stays.
INSERT INTO engine_payloads (sha256, size_bytes, body, created_at)
VALUES (sqlc.arg(sha256), sqlc.arg(size_bytes), sqlc.arg(body), sqlc.arg(created_at))
ON CONFLICT (sha256) DO NOTHING;

-- name: GetPayload :one
SELECT body FROM engine_payloads WHERE sha256 = ?;

-- name: DeleteUnreferencedPayloads :execrows
-- Deletes at most batch of the payloads that no run, step or gate references. A *_ref
-- column holds a PayloadRef, and a fork's overrides hold one in each output. A column
-- that comes to hold a reference must be added here, or this deletes its payloads.
-- undo_spec holds a whole call, not a reference. A reference to an inline value has no
-- sha256, so the list has an empty string for it: one NULL in a NOT IN list would keep
-- every payload.
DELETE FROM engine_payloads
WHERE sha256 IN (
    SELECT p.sha256 FROM engine_payloads AS p
    WHERE p.sha256 NOT IN (
        SELECT coalesce(json_extract(input_ref, '$.sha256'), '') FROM engine_steps
        UNION ALL SELECT coalesce(json_extract(effective_input_ref, '$.sha256'), '') FROM engine_steps
        UNION ALL SELECT coalesce(json_extract(output_ref, '$.sha256'), '') FROM engine_steps
        UNION ALL SELECT coalesce(json_extract(input_ref, '$.sha256'), '') FROM engine_gates
        UNION ALL SELECT coalesce(json_extract(edited_input_ref, '$.sha256'), '') FROM engine_gates
        UNION ALL SELECT coalesce(json_extract(supplied_output_ref, '$.sha256'), '') FROM engine_gates
        UNION ALL SELECT coalesce(json_extract(tool_catalog_ref, '$.sha256'), '') FROM engine_runs
        UNION ALL SELECT coalesce(json_extract(output_ref, '$.sha256'), '') FROM engine_runs
        UNION ALL SELECT coalesce(json_extract(o.value, '$.output.sha256'), '')
            FROM engine_runs AS r, json_each(r.overrides) AS o
    )
    LIMIT sqlc.arg(batch)
);
