-- A trace's input and output were truncated past 64 KB with no record of it, where a
-- span keeps a flag, the original size and the reason (#382). The trace now keeps the
-- same columns as the span. A trace stored before this migration reads as not truncated.
-- SQLite schema 0004 adds the same columns.
ALTER TABLE traces
    ADD COLUMN input_truncated BOOLEAN DEFAULT FALSE,
    ADD COLUMN input_original_size_bytes BIGINT,
    ADD COLUMN input_truncation_reason TEXT,
    ADD COLUMN output_truncated BOOLEAN DEFAULT FALSE,
    ADD COLUMN output_original_size_bytes BIGINT,
    ADD COLUMN output_truncation_reason TEXT;
