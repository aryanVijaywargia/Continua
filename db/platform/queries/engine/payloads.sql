-- name: PutPayload :exec
-- A payload with the same hash has the same bytes, unless the file is damaged: then these
-- bytes repair it.
INSERT INTO engine_payloads (sha256, size_bytes, body, created_at)
VALUES (sqlc.arg(sha256), sqlc.arg(size_bytes), sqlc.arg(body), sqlc.arg(created_at))
ON CONFLICT (sha256) DO UPDATE SET body = excluded.body WHERE engine_payloads.body <> excluded.body;

-- name: GetPayload :one
SELECT body FROM engine_payloads WHERE sha256 = ?;

-- name: PayloadPage :many
-- The hashes of at most batch payloads after the hash after, in order: the payloads that
-- one transaction of retention checks.
SELECT sha256 FROM engine_payloads
WHERE sha256 > sqlc.arg(after)
ORDER BY sha256
LIMIT sqlc.arg(batch);

-- name: DeleteUnreferencedPayloads :execrows
-- Deletes the payloads with a hash after after and up to through that no run, step or
-- gate references. A *_ref column holds a PayloadRef, and a fork's overrides hold one in
-- each output; undo_spec holds the one of the arguments of the undo. A column that comes to
-- hold a reference must be added here and indexed (db/schema/engine/0005). Each lookup uses
-- the index of its column: the unary + drops the TEXT affinity of the payload's hash, which
-- would keep SQLite from using an index on an expression.
DELETE FROM engine_payloads
WHERE sha256 > sqlc.arg(after) AND sha256 <= sqlc.arg(through)
    AND NOT EXISTS (SELECT 1 FROM engine_steps
        WHERE json_extract(input_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_steps
        WHERE json_extract(effective_input_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_steps
        WHERE json_extract(output_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_steps
        WHERE json_extract(undo_spec, '$.args.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_gates
        WHERE json_extract(input_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_gates
        WHERE json_extract(edited_input_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_gates
        WHERE json_extract(supplied_output_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_runs
        WHERE json_extract(tool_catalog_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_runs
        WHERE json_extract(output_ref, '$.sha256') = +engine_payloads.sha256)
    AND NOT EXISTS (SELECT 1 FROM engine_runs AS r, json_each(r.overrides) AS o
        WHERE r.overrides IS NOT NULL AND json_extract(o.value, '$.output.sha256') = +engine_payloads.sha256);
