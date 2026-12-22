-- What each session did in each quarter of an hour, for the charts. A chart of months reads this
-- small table, and not all steps. Every zone of today starts its days at a quarter.
CREATE TABLE activity (
    session            INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    -- Counted from the Unix epoch.
    quarter            INTEGER NOT NULL,
    -- '' for what is no answer of a model.
    model              TEXT    NOT NULL,
    first_at           INTEGER NOT NULL,
    input_tokens       INTEGER NOT NULL,
    cache_write_tokens INTEGER NOT NULL,
    cache_read_tokens  INTEGER NOT NULL,
    output_tokens      INTEGER NOT NULL,
    cost_nanos         INTEGER NOT NULL,
    unpriced_answers   INTEGER NOT NULL,
    PRIMARY KEY (session, quarter, model)
) STRICT, WITHOUT ROWID;

-- Later the rows of a session are computed again with its other totals (internal/coding/owner.go).
INSERT INTO activity
SELECT sources.session, steps.started_at / 900000000, CASE steps.kind WHEN 'LLM' THEN steps.name ELSE '' END, min(steps.started_at),
       sum(steps.input_tokens), sum(steps.cache_write_tokens), sum(steps.cache_read_tokens), sum(steps.output_tokens),
       coalesce(sum(steps.cost_nanos), 0),
       sum(steps.cost_nanos IS NULL AND steps.input_tokens + steps.cache_write_tokens + steps.cache_read_tokens + steps.output_tokens > 0)
FROM steps
JOIN messages ON messages.id = steps.message
JOIN sources ON sources.id = steps.source
WHERE messages.counted_in IS NULL
GROUP BY 1, 2, 3;

-- A session is also there where it started, with its first prompt.
INSERT OR IGNORE INTO activity
SELECT id, started_at / 900000000, '', started_at, 0, 0, 0, 0, 0, 0 FROM sessions WHERE started_at IS NOT NULL;
