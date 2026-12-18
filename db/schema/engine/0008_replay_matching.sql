-- Replay matching (#590). A recorded step of the source run is consumed once a step of the
-- replay run has it as its source_seq. A begin in a replay run looks up whether a step of the
-- source is consumed: by this index, also when the replay run has thousands of steps.
CREATE INDEX idx_engine_steps_source ON engine_steps (run_id, source_seq) WHERE source_seq IS NOT NULL;
