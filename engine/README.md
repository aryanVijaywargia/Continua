# Continua Engine

The durable execution engine for AI agent workflows.

**Status:** Durable runtime implemented (preview). Executes Go-defined workflows end-to-end — activities, timers, signals, child workflows, cancellation, continue-as-new — with event-sourced history and crash-recovery replay across restarts. The public REST control plane is preview-gated and workflow authoring is Go-only.

## Scope

The engine module ships a working durable runtime:

- a dedicated Postgres `engine` schema with reversible migrations
- sqlc-backed query generation under `engine/db/gen/go/`
- an engine-local store with its own pgx connection pool and transaction support
- a workflow worker that claims runs, replays event-sourced history, and drives them to a terminal result
- an activity worker that claims tasks, runs handlers, and records completions/failures with retry backoff
- durable primitives: activities, timers, signals, child workflows, cancellation, and continue-as-new
- crash-recovery: runs and activities resume across process restarts via leases + history replay (see the restart suite in `cmd/continua-engine/runtime_e2e_test.go`)
- projection of run state into `public.traces` for the debugger's engine-runs console
- a `continua-engine` CLI with `version`, `migrate`, `serve`, `start`, `signal`, `cancel`, and `inspect`

What is still **preview / not yet there**:

- workflow authoring is Go-only — no TypeScript/Python authoring SDK
- no dynamic definition loading: your workflows compile into your own worker program (see [Run your own workflows](#run-your-own-workflows)); `continua-engine serve` and `start` use only the built-in dark-launch demo definitions
- the public `/v1/engine/*` REST control plane is gated behind `ENGINE_PUBLIC_API_ENABLED` (#336); `X-Continua-Engine-Preview: 1` is optional and deprecated

## Run your own workflows

The supported way to run your own workflows is a Go program that embeds `pkg/runtime`:

1. Copy [`examples/worker-template`](./examples/worker-template) into a new Go module outside this repository.
2. Add `replace github.com/continua-ai/continua/engine => <path to your Continua clone>/engine` to its `go.mod`, then run `go get ./...`. The module path does not match the GitHub repository, so Go cannot download the module.
3. Build it and run it with the same `ENGINE_*` environment as `serve`. `runtime.OptionsFromEnv` reads every setting.
4. Start runs through `POST /v1/engine/runs` on the platform server.

The full walkthrough is [`docs-site/guides/run-your-own-workflows.mdx`](../docs-site/guides/run-your-own-workflows.mdx).
All workers on one engine database must register the same definitions.

## Activity Leases

Local activity workers heartbeat claimed tasks at half of the configured activity lease TTL while the handler is running. If the worker process crashes, the heartbeat stops, the lease expires, and the task becomes claimable by another worker.

Activity handlers must therefore be idempotent: activity execution is at-least-once across process crashes. If a running handler loses its lease, such as due to a slow heartbeat, its context is cancelled, but a reclaimed execution may briefly run concurrently until cancellation takes effect. After a genuine process crash, the prior execution is gone; a new worker resumes the task sequentially once the lease expires.

Each claim counts as an attempt. A lost lease allows two claims beyond the task's `max_attempts`; after that, the worker fails the task with `activity_lease_expired`, so a handler that crashes its process cannot run forever. The remote claim API applies the same limit to remote tasks. A graceful shutdown hands its claims back without using up an attempt.

A worker runs up to `ENGINE_ACTIVITY_CONCURRENCY` (default 5) local handlers at once. A handler that panics or returns output that Postgres cannot store as JSON (not valid JSON, or a string with a NUL) fails its attempt with `activity_panic` or `activity_invalid_output`; the worker keeps running. `ActivityOptions.StartToCloseTimeout` bounds one local attempt: when it passes, the handler's context is cancelled and the attempt fails with `activity_timeout` at once. The worker does not wait for the handler, so a handler that ignores its context keeps running in the background, possibly next to a retry; handlers must return when their context is cancelled. The retry policy decides whether each of these failures gets another attempt.

## Timers

The maintenance loop wakes a waiting run when its timer is due. It polls every `ENGINE_MAINTENANCE_POLL_INTERVAL`, when the next pending timer is due, and after each workflow activation, which can schedule a new timer. So a timer fires close to its due time, not at the next poll interval.

## Storage Model

`engine/` is an isolated Go module, but not a mandate for a separate physical database.

Current implemented guidance is:

- keep engine runtime state in the dedicated Postgres `engine` schema
- keep engine migrations, sqlc outputs, and runtime code isolated under `engine/`
- share the same physical Postgres deployment as the main `Continua` product by default
- use a separate engine connection pool so workflow/activity workers do not starve control-plane or debugger traffic
- avoid cross-schema foreign keys to `public.projects` in the foundation phase

### Definition Catalog

`engine.definition_catalog` reflects the definitions registered in the live engine runtime.
At startup, every engine runtime (an embedded worker or `continua-engine serve`)
rewrites the catalog by upserting its registered definitions and deleting all other rows.
The platform `StartRun` path validates requests against this catalog, so inserting
catalog rows out of band is unsupported; those rows are removed at the next runtime start. Richer liveness metadata is future work tracked
by the "definition catalog as registry truth" issue (#163).

## Module Isolation

This is a fully isolated Go module with its own internal packages and generated DB layer.

| Can Do | Cannot Do |
|--------|-----------|
| ✅ Import own `internal/*` | ❌ Import root's `internal/*` |
| ✅ Import own `db/gen/go/*` | ❌ Import root's `db/gen/go/*` |

## Building

```bash
make build-engine
```

## CLI

The engine CLI is built as `bin/continua-engine`.

```bash
bin/continua-engine version
bin/continua-engine migrate up
bin/continua-engine migrate down 1

# durable runtime with the built-in dark-launch demo definitions only
bin/continua-engine serve                                   # run workflow + activity + maintenance + projector workers
bin/continua-engine start  --instance-key <k> --definition <name> --version <v> --request-key <r> [--input <json>]

# control and read any instance in ENGINE_PROJECT_ID (default: the demo project)
bin/continua-engine signal --instance-key <k> --signal-name <s> [--payload <json>]
bin/continua-engine cancel --instance-key <k>
bin/continua-engine inspect --instance-key <k>              # dump instance state + history as JSON
```

Database config is env-only:

- `ENGINE_DATABASE_URL` overrides `DATABASE_URL`
- `DATABASE_URL` is the fallback when no engine-specific URL is set
- `ENGINE_PROJECT_ID` scopes `serve` (and any worker that uses `runtime.OptionsFromEnv`) to an existing platform project; startup fails if
  that project row is missing. `signal`, `cancel`, and `inspect` look up the instance key in
  `ENGINE_PROJECT_ID`, or in the demo project `00000000-0000-0000-0000-000000000001` when it is
  not set. The dark-launch `start` command always uses the demo project and bootstraps only its
  local demo project row for CLI demo runs.

## Schema Overview

The foundation migration creates these engine tables:

- `engine.instances`
- `engine.runs`
- `engine.history`
- `engine.inbox`
- `engine.activity_tasks`
- `engine.request_dedupe`
- `engine.projection_checkpoints`

It also defines engine-local enums for instance lifecycle, run lifecycle, activity task status, inbox status, and request dedupe status.
