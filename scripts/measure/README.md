# scripts/measure

`make measure` records what the Continua server costs on this machine, so each phase of the local-first plan has a number to beat.

The tool builds `./cmd/continua` into a temp directory and runs `continua migrate up`. By default it measures the server a user runs: no `DATABASE_URL`, data in SQLite in a temp `CONTINUA_HOME`. A run takes about 45 seconds.

`MEASURE_STORE=postgres make measure` measures the server on Postgres. It needs a running Postgres server: set `MEASURE_POSTGRES_URL` to a database on that server (default `postgres://continua:continua@localhost:5432/postgres?sslmode=disable`). The user must be able to create databases. The tool creates its own database and drops it at the end.

| Metric | How |
|---|---|
| Startup to healthy | From process start to the first `200` from `/api/health`. Median of 3 starts. |
| Idle RSS and CPU | One server, from 11 s after it is healthy (Postgres has then flushed the startup statistics) for 30 s. `ps` on macOS, `/proc` on Linux. |
| Idle memory | The RSS at the end of the same window, without the clean pages of files, such as the code of the binary: the OS drops those at once when it needs memory, and reads them again from the file. The physical footprint of `vmmap --summary` on macOS (the Memory column of Activity Monitor), `RssAnon` plus `RssShmem` of `/proc/<pid>/status` on Linux. |
| Idle growth of continua.db and its WAL | SQLite: the change in the size of `continua.db` and `continua.db-wal` over the same 30 s. A commit appends its pages to the WAL, so an idle server that writes grows it. |
| Idle SQL transactions | Postgres: `xact_commit + xact_rollback` of the database in `pg_stat_database`, over the same 30 s. |
| Ingest | 250 `POST /v1/ingest` batches from 4 clients to the same server. One batch is 1 trace, 20 spans and 10 events, about 31 KB of JSON. |
| Peak RSS | Maximum resident memory of that server process over its whole run (startup, idle and ingest), from the OS after it exits. |

## With the AI preview on (`MEASURE_AI=1`, #625)

`make measure-ai` measures the resource rows of the AI release gate. It starts the server with `CONTINUA_AI_PREVIEW=1` and a local stub of an OpenAI-compatible embedding server, which answers at once with a vector made from each text. Its key, `not-a-real-key`, keeps the server away from the keychain, and the temp `CONTINUA_HOME` keeps it away from `~/.continua`. No request leaves the machine.

| Step | What it adds |
|---|---|
| Idle, empty database | The rows above, over 60 s, as the gate asks for a minute. |
| Ingest | 1,500 batches: 30,000 spans. |
| Idle with 30,000 spans, before the first AI request | The same rows, over 60 s, after a wait of 2 min 15 s. An idle Go server gives back the memory of an ingest only after a GC, which the runtime forces every 2 minutes. |
| First AI request | `GET /api/ai/settings`, which starts the AI service, and the daily token cap set to 0 (none): the index reads more tokens than the default cap, and the stub costs nothing. On SQLite, semantic search on with the stub, and a semantic query; the row records the time until the index covers every span. Postgres answers 501, and the semantic rows are n/a. |
| Idle with 30,000 spans, after the first AI request | The same rows, over 60 s, after the same wait. The spans are the same as in the window before, so the change is the cost of AI. On SQLite the idle CPU row is the cost of the semantic sweeper, which runs every 30 s once semantic search is on. |
| Ingest with semantic search on | 30,000 more spans. |
| Ingest with semantic search on and queries | 30,000 more spans, with a semantic query each 100 ms, so the index catches up all the time: the worst case of #618. |

The run ends with an "AI release gate" table, and exits with an error when a row with a mark fails:

- idle memory at most 45 MB with an empty database, and with 30,000 spans after the first AI request;
- no more idle SQL after the first AI request than before it, with the same spans;
- ingest at least 10,000 spans/s, also with semantic search on;
- no failed query in the ingest with queries.

The rows "record" have no mark. The memory rows show the RSS too. The mark is on the idle memory and not on the RSS since #737: on macOS the RSS of the same idle server, before any AI request, was 27.5 MB in one run and 46.2 MB in another, as the OS kept the clean pages of the binary resident (about 16 to 22 MB) or not. On SQLite the idle SQL row compares the growth of the database files, which does not show reads; only Postgres counts each statement. A run takes about 9 minutes. Ctrl-C stops it with status 130, and it still stops the server and drops its database.

### First run (2026-12-18)

Commit `a3ced13f` (main with #734, and this tool), SQLite, Apple M5 Pro, macOS 27, Go 1.25.12, `GOMAXPROCS=3 nice -n 10`, one run on a quiet machine. The embedding stub gives 256 numbers a vector; a real model gives more, such as 500 for text-embedding-3, so a real index holds more.

| AI release gate | Value | Result |
|---|---|---|
| Idle RSS, empty database, before the first AI request, at most 45 MB | 31.9 MB | PASS |
| Idle RSS with 30000 spans, before the first AI request | 27.5 MB | record |
| Idle RSS with 30000 spans, after the first AI request, at most 45 MB | 55.7 MB (+28.2 MB) | FAIL |
| No idle AI SQL: the idle count after the first AI request is not more than before it | 0 before, 0 after | PASS |
| Ingest, at least 10,000 spans/s | 10563 spans/s | PASS |
| Ingest with semantic search on, at least 10,000 spans/s | 10665 spans/s | PASS |
| Ingest with semantic search on and a semantic query each 100 ms: no query fails, the speed is a record | 9419 spans/s, 0 of 12 queries failed | PASS |
| Idle CPU after the first AI request, the semantic sweeper on | 0.02 % of one core | record |

Other rows of the run: startup 12 ms; first catch-up of the semantic index 5.6 s for 30,000 spans; 523 requests to the stub; peak RSS 64.6 MB.

The memory row fails. With the same 30,000 spans, the idle server holds 28.2 MB more after the first AI request and the catch-up of the semantic index, also 3 minutes after a forced GC. The idle CPU of the sweeper (0.02 %) and the idle writes (0 bytes) are no problem. An earlier run of this tool, which measured the "after" window without the same "before" window, gave 45.0 MB after the first AI request: the size of this cost changes from run to run. Before the flag goes, find what holds the memory (the heap of the AI service, the vector index, or the page cache of SQLite) and run the check again.

The ingest with a semantic query each 100 ms, the worst case of #618, is 9,419 spans/s. It is a record with no mark: the gate asks for ingest with semantic search on, which the row above it measures. An earlier version of this tool gave the mark to the worst case, and it failed there (9,584 spans/s).

### What held the memory (#737)

A server with a debug listener (not in the tree) gave heap profiles, `runtime/metrics`, the allocator counters of `modernc.org/libc` and `vmmap` before and after the first AI request and the catch-up, each after a forced GC:

- The Go runtime held 18.5 MB of mapped memory before and after, and its live heap stayed at 3 to 4.6 MB. The AI service, the agent and the semantic index hold nothing that counts.
- The C heap of SQLite (`modernc.org/libc`) grew from 9.1 MB to 20.1 to 22.1 MB, in 1 MiB slabs of 64 KiB pages, also when the number of its live allocations went back to the value before. The catch-up and the semantic queries read every span and every vector through the four read connections, and each filled its page cache up to SQLite's default of 2 MB. The allocator puts a 4 KiB page into an 8 KiB slot, and keeps the slabs when SQLite frees them; on macOS its `MADV_DONTNEED` does not take the pages away. The four read connections held about 13 MB more.
- With `cache_size` 500 KiB on the read connections, the C heap grew to 13.1 MB instead of 22.1 MB. The write connection, which ingest uses, keeps 2 MB. Reads of the trace list took 0.3 ms more (0.8 ms instead of 0.5 ms with 30,000 spans), and the searches took as long (28 to 70 ms).
- The rest of the RSS is the clean pages of the binary, about 16 to 22 MB, which the OS keeps resident or not. They made the RSS of the same idle server, before any AI request, 27.5 MB in one run and 46.2 MB in another. So the mark is now on the idle memory without them.

Commit `64024f56` with #737, SQLite, the same machine and settings as the first run, the RSS shown in brackets. Without the change (`cache_size` of SQLite's default):

| AI release gate | Value | Result |
|---|---|---|
| Idle memory, empty database, before the first AI request, at most 45 MB | 15.5 MB (RSS 31.9 MB) | PASS |
| Idle memory with 30000 spans, before the first AI request | 26.2 MB (RSS 35.9 MB) | record |
| Idle memory with 30000 spans, after the first AI request, at most 45 MB | 42.7 MB, +16.5 MB (RSS 58.8 MB, +22.9 MB) | PASS |

With it, two runs in a row:

| AI release gate | Run 1 | Run 2 | Result |
|---|---|---|---|
| Idle memory, empty database, before the first AI request, at most 45 MB | 15.5 MB (RSS 32.1 MB) | 15.4 MB (RSS 31.9 MB) | PASS |
| Idle memory with 30000 spans, before the first AI request | 25.9 MB (RSS 46.2 MB) | 25.7 MB (RSS 46.2 MB) | record |
| Idle memory with 30000 spans, after the first AI request, at most 45 MB | 30.2 MB, +4.3 MB (RSS 51.8 MB, +5.6 MB) | 30.6 MB, +4.9 MB (RSS 51.7 MB, +5.5 MB) | PASS |
| No idle AI SQL: the idle count after the first AI request is not more than before it | 0 before, 0 after | 0 before, 0 after | PASS |
| Ingest, at least 10,000 spans/s | 11396 spans/s | 11430 spans/s | PASS |
| Ingest with semantic search on, at least 10,000 spans/s | 10559 spans/s | 10710 spans/s | PASS |
| Ingest with semantic search on and a semantic query each 100 ms: no query fails, the speed is a record | 9353 spans/s, 0 of 14 failed | 9255 spans/s, 0 of 14 failed | PASS |
| Idle CPU after the first AI request, the semantic sweeper on | 0.02 % of one core | 0.02 % of one core | record |

Other rows of the two runs: startup 12 and 18 ms; first catch-up 5.1 s; 524 and 527 requests to the stub; peak RSS 58.3 and 60.5 MB.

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

The idle SQL load is River: it polls each of its 4 queues once a second, plus leader election. In 3 later runs, one showed 10.5 per second: the first pass of River's maintenance work can fall inside the window. Run it again when this number looks high.

River is gone since #443. The idle server now sends 0.0 SQL transactions per second, also with engine retention on: its timer runs at start, inside the 11 s before the idle window, and then every 24 h.

## SQLite (no `DATABASE_URL`, #453)

2026-12-12, commit `e0725b4` plus #453. Same machine, macOS 27, Go 1.25.12, modernc.org/sqlite v1.59.0. A Postgres run on the same day gave startup 30 ms, idle RSS 28.4 MB, 0.0 SQL transactions per second, 15,002 spans/s and peak RSS 37.1 MB.

| Metric | Value | Range over 3 runs |
|---|---|---|
| Startup to healthy (median of 3) | 12 ms | 11 to 13 ms |
| Idle RSS | 26.2 MB | 26.2 to 26.3 MB |
| Idle CPU (30 s) | 0.00 % of one core | 0.00 % |
| Idle growth of continua.db and its WAL | 0 bytes | 0 bytes |
| Ingest 5,000 spans (250 batches, 4 clients, sync) | 1.22 s, 4,089 spans/s | 3,822 to 4,089 spans/s |
| Peak RSS (whole run, includes ingest) | 43.5 MB | 43.5 to 43.7 MB |

Ingest is slower than on Postgres. Most of a batch's time is statement preparation: the sqlc code passes the SQL text on each call, and modernc.org/sqlite prepares it again each time. Preparing `UpsertSpan` (with its span triggers) takes about 180 µs and `UpsertTrace` about 120 µs, so the 20 spans of a batch cost about 3.5 ms of its 4.9 ms. Prepared statements remove most of that (#569, below).

These runs used `synchronous=NORMAL`. With `synchronous=FULL`, which the store uses since QA of #453, one run gave the same numbers: 12 ms, 26.4 MB idle, 0 bytes, 3,986 spans/s, 44.1 MB peak. On macOS a plain fsync does not flush the drive's cache, so FULL costs little there.

## SQLite with prepared statements (#569)

2026-12-15, same machine, macOS 27, Go 1.25.12, modernc.org/sqlite v1.59.0. The store now prepares every query once on its write connection, and a write transaction runs the prepared statements. Before is commit `82ec380` (the #453 merge), after is commit `8a6d937`; 3 runs each.

| Metric | Before | After |
|---|---|---|
| Startup to healthy (median of 3) | 12 ms (12 to 12) | 12 ms (11 to 18) |
| Idle RSS | 26.4 MB (26.0 to 26.6) | 28.5 MB (28.3 to 28.6) |
| Idle CPU (30 s) | 0.00 % of one core | 0.00 % of one core |
| Idle growth of continua.db and its WAL | 0 bytes | 0 bytes |
| Ingest 5,000 spans (250 batches, 4 clients, sync) | 3,976 spans/s (3,889 to 3,998) | 13,549 spans/s (13,237 to 13,878) |
| Peak RSS (whole run, includes ingest) | 43.5 MB (43.0 to 43.6) | 44.5 MB (44.0 to 44.6) |

In the process, without HTTP, 2,000 of the same batches from one client took 5.00 ms a batch before (median 4.40 ms) and 1.40 ms after (median 0.81 ms). Idle RSS is about 2 MB higher; the prepared statements that the write connection keeps hold about 0.8 MB of it.

Per-commit `fullfsync` (macOS). With `fullfsync(1)` on the write connection as well, so that each commit waits for `F_FULLFSYNC`, 3 runs gave 3,518 spans/s (3,459 to 3,523). That is below the 10,000 spans/s of the plan, so the store keeps `checkpoint_fullfsync` only: one full flush per checkpoint. The package comment of `internal/store/sqlite` records the decision.

## Differences from issue #437

- The idle window is 30 s, not 60 s, so a run takes about 45 s. River polls at a steady rate, and 30 s gives the same 4.4 per second as the 60 s manual measurement behind the plan.
- It counts transactions, not statements. `pg_stat_database` counts transactions for each database; a statement count needs the `pg_stat_statements` extension, which a default Postgres does not load.
- Peak RSS is the high-water mark of the server process over the whole run, not a sample taken after the ingest. The ingest sets the peak (idle RSS is about 27 MB), and the OS value is exact.
- It does not need `psql`: it talks to Postgres through pgx.
