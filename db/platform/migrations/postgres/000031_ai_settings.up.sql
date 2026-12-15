-- The AI settings (#620), as db/schema/0003_ai_settings.sql holds them on SQLite. API
-- keys are never here.
CREATE TABLE ai_settings (
    key        TEXT        PRIMARY KEY,
    value      TEXT        NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
