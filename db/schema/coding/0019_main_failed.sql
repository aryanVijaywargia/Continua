-- 1 when an error mark of the line can only be from its main command. What was read before this is read
-- again. Of a file that is gone only a line with one command is known.
ALTER TABLE commands ADD COLUMN main_failed INTEGER NOT NULL DEFAULT 0 CHECK (main_failed IN (0, 1));

UPDATE commands SET main_failed = 1
WHERE program IS NOT NULL AND command NOT GLOB '*[;&|`(]*' AND command NOT GLOB '!*' AND instr(command, char(10)) = 0
  AND (SELECT mark FROM steps WHERE steps.source = commands.source AND steps.seq = commands.seq) = 'error';
