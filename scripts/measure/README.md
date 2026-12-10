# scripts/measure

`make measure` records what the Continua server costs on this machine, so each phase of the local-first plan has a number to beat.

It needs a running Postgres server. Set `MEASURE_POSTGRES_URL` to a database on that server (default `postgres://continua:continua@localhost:5432/postgres?sslmode=disable`). The user must be able to create databases. The tool builds `./cmd/continua` into a temp directory, creates its own database, runs `continua migrate up`, and drops the database at the end. A run takes about 45 seconds.

| Metric | How |
|---|---|
| Startup to healthy | From process start to the first `200` from `/api/health`. Median of 3 starts. |
| Idle RSS and CPU | One server, from 11 s after it is healthy (Postgres has then flushed the startup statistics) for 30 s. `ps` on macOS, `/proc` on Linux. |
| Idle SQL transactions | `xact_commit + xact_rollback` of the database in `pg_stat_database`, over the same 30 s. |
| Ingest | 250 `POST /v1/ingest?sync=true` batches from 4 clients to the same server. One batch is 1 trace, 20 spans and 10 events, about 31 KB of JSON. |
| Peak RSS | Maximum resident memory of that server process over its whole run (startup, idle and ingest), from the OS after it exits. |

## Baseline

2026-12-11, commit `94b4a57` (before Phase 1). Apple M5 Pro (18 cores, 24 GB), macOS 27, Go 1.25.12, PostgreSQL 16.13 (Homebrew, default configuration, shared with other local databases).

| Metric | Value | Range over 3 runs |
|---|---|---|
| Startup to healthy (median of 3) | 17 ms | 17 to 23 ms |
| Idle RSS | 27.1 MB | 21.6 to 27.1 MB |
| Idle CPU (30 s) | 0.30 % of one core | 0.27 to 0.30 % |
| Idle SQL transactions | 4.4 per second | 4.2 to 4.4 per second |
| Ingest 5,000 spans (250 batches, 4 clients, sync) | 0.37 s, 13,650 spans/s | 10,273 to 13,650 spans/s |
| Peak RSS (whole run, includes ingest) | 37.1 MB | 35.0 to 37.1 MB |

The idle SQL load is River: it polls each of its 4 queues once a second, plus leader election.
