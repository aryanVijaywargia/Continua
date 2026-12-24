-- An agent can also write the line that the instructions of a project lack. The line stays with its repair until the
-- user discards it.
-- The finding or the habit that asks for it. NULL for a repair of skills.
ALTER TABLE repairs ADD COLUMN subject TEXT;
-- What the agent wrote. NULL while there is nothing.
ALTER TABLE repairs ADD COLUMN line TEXT;
