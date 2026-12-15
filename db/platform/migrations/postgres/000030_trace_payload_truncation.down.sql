ALTER TABLE traces
    DROP COLUMN input_truncated,
    DROP COLUMN input_original_size_bytes,
    DROP COLUMN input_truncation_reason,
    DROP COLUMN output_truncated,
    DROP COLUMN output_original_size_bytes,
    DROP COLUMN output_truncation_reason;
