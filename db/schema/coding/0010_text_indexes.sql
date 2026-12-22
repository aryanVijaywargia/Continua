-- The text of a call can fill many pages, and SQLite reads them all to get to what comes after it in
-- the row. These two answer from the index: is any text too old, and which results are large?
CREATE INDEX idx_texts_stored_at ON texts (at) WHERE state = 'stored';
CREATE INDEX idx_texts_output_bytes ON texts (source, n, original_bytes) WHERE role = 'output';
