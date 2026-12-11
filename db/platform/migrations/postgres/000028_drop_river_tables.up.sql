-- River goes (#443). The server runs engine retention on a timer in its own process
-- (internal/maintenance), and no table holds jobs any more. The tables, the function
-- and the type that 000003 created for River go.
--
-- A River job still queued has no worker after this release, and none of them holds
-- data the server acknowledged: 000025 deleted the trace rollup jobs and 000027 the
-- async ingest and payload cleanup jobs. The one kind left, engine retention, keeps no
-- state: the timer runs retention at start, from the age and status of each run.
DROP TABLE river_client_queue, river_client, river_queue, river_leader, river_job, river_migration;
DROP FUNCTION river_job_state_in_bitmask(BIT(8), river_job_state);
DROP TYPE river_job_state;
