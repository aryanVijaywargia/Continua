-- The AI settings (#620): the model provider, endpoint and models, the capabilities
-- that a connection test measured, the hosts the user agreed to send data to, and the
-- projects that turned redaction off. Each is one key and its value. API keys are never
-- here: they live in the environment, the OS keychain or credentials.json, because people
-- copy and share this file.
CREATE TABLE ai_settings (
    key        TEXT    NOT NULL PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
