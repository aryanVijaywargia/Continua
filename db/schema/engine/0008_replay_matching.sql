-- Replay matching (#590). A recorded step of the source run is consumed once a step of the
-- replay run has it as its source_seq. Each step of the source that a begin in a replay run
-- looks at needs whether it is consumed: this index answers that with one lookup of
-- (replay run, source_seq), also when the replay run has thousands of steps. The steps of the
-- source are read by their primary key range.
CREATE INDEX idx_engine_steps_source ON engine_steps (run_id, source_seq) WHERE source_seq IS NOT NULL;
