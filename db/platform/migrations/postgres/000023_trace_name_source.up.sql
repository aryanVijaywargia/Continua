-- Where a trace's name came from, so a weaker name never replaces a stronger one from an
-- earlier ingest: 0 the producer set it (a native client, an OTLP workflow name), 1 the
-- OTLP root span's name, 2 a fallback guess (the OTLP earliest span's name). A name a
-- trace already holds is kept as producer-set.
ALTER TABLE traces
    ADD COLUMN name_source SMALLINT NOT NULL DEFAULT 0
    CONSTRAINT traces_name_source_check CHECK (name_source BETWEEN 0 AND 2);
