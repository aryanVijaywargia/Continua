-- The undo of a completed write (#601). undo_spec is JSON {server, tool, args, idempotent,
-- instruction, reason, policy_version, policy_rule}, written when the step completes, and args is
-- a payload reference. So retention (0005) looks up the payloads of undo_spec too: the arguments
-- of an undo stay as long as their step.
CREATE INDEX idx_engine_steps_undo_args_sha256 ON engine_steps (json_extract(undo_spec, '$.args.sha256'))
    WHERE json_extract(undo_spec, '$.args.sha256') IS NOT NULL;
