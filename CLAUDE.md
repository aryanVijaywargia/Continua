<!-- OPENSPEC:START -->
# OpenSpec Instructions

These instructions are for AI assistants working in this project.

If `openspec/` is present in the working tree, open `@/openspec/AGENTS.md` when the request:
- Mentions planning or proposals (words like proposal, spec, change, plan)
- Introduces new capabilities, breaking changes, architecture shifts, or big performance/security work
- Sounds ambiguous and you need the authoritative spec before coding

`openspec/` is gitignored: it's the internal product-development record, present only on the maintainer's local checkout. External contributors will not have it; in that case, fall back to checked-in code and [docs-site/](./docs-site/) as the authoritative sources.

Keep this managed block so 'openspec update' can refresh the instructions.

<!-- OPENSPEC:END -->

# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Current Baseline

Continua is a Go/React monorepo for a single-user local tool: one `continua` binary serves the API and the embedded console. It stores its data in SQLite at `$CONTINUA_HOME/continua.db` (default `~/.continua`); with `DATABASE_URL` it uses Postgres, which the durable engine needs until Phase 3 (#462). It has two runtimes:

1. **Observability platform** (production-shaped): synchronous REST ingest → SQLite (default) or Postgres storage → REST read APIs → embedded React debugger UI for traces, sessions, span trees, payload inspection, and merged timelines.
2. **Durable execution engine** (preview): the `continua-engine` worker runtime executes Go-defined workflows end-to-end — activities, timers, signals, child workflows, cancellation, continue-as-new — with event-sourced history and crash-recovery replay. It projects run state into the platform's tables for the engine-runs console.

Engine caveats (keep these accurate): workflow authoring is Go-only; the supported way to run user workflows is a Go program that embeds `engine/pkg/runtime` and loads config with `runtime.OptionsFromEnv` (template `engine/examples/worker-template`, guide `docs-site/guides/run-your-own-workflows.mdx`); there is no dynamic definition loading; `continua-engine serve` and `start` use only the built-in dark-launch demo definitions (`start` on a fixed demo project); and the public `/v1/engine/*` REST control plane is always on, with no setting or preview header, but its contract is not frozen. Engine crash-recovery workflow replay is implemented in `engine/internal/workflow/replay.go`. Not implemented anywhere in this tree: platform trace-replay execution (re-running recorded traces against new code or model versions), a live WebSocket runtime, proxy capture, and a TypeScript SDK.

Start discovery from:
- `AGENTS.md`
- `docs-site/concepts/overview.mdx` (current architecture)
- `docs-site/concepts/data-model.mdx`
- `.claude/skills/references/decisions.md` (if present locally)
- the live package you are editing

Use the checked-in code, contracts, and migrations as the authoritative current-state baseline. `docs/DEBUGGER_PLATFORM_BASELINE.md` and `docs/PHASE5_CURRENT_STATE_REPORT.md` are gitignored historical context: use them only if present locally; do not rely on them in external clones.

## What Exists Today

### Active platform areas
- `cmd/continua`: Cobra commands for `serve` (the default; applies platform migrations at start, engine schema on the first `/v1/engine/*` request other than the health poll; `--open` opens the console; without `PORT` it takes the next free port when 8080 is in use), `demo` (loads the embedded sample traces in `cmd/continua/demodata` into project `demo` through the ingest service), `doctor` (version, data file, schema versions, port and engine status), `reset` (deletes the SQLite file and its WAL and shared-memory files; SQLite only), `export <trace>` (one trace into its own SQLite file; SQLite only), `tools` (`list` and `call` the read tools of `internal/tools` on a read-only store, with no server), `mcp wrap` (the MCP shim: runs or connects to an MCP server for an agent and journals each `tools/call` over HTTP, #150), `mcp add|list|remove` (the HTTP MCP servers that agents reach through the server at `/mcp/{server}`, in `mcp-servers.json` in `CONTINUA_HOME`; #585), `run -- <cmd>` (runs an agent as one run that the shims under it join, by `CONTINUA_RUN_ID` or by their process chain; passes the terminal, signals and exit code through, #584), `engine` (HTTP clients of a running server: `policy apply|show|test`, `gates` and `decide`, #597; and `undo --run R`, which runs the undo of a run whose MCP servers no open agent has: it starts them as the run had them, makes the calls and ends them, #603), hidden `migrate` and `repair-totals`, `version`
- `internal/api`: auth middleware, handlers, mappers, timeline pagination
- `internal/ingest`: synchronous ingest orchestration and shared write path
- `internal/maintenance`: the engine retention timer (at start, then every 24 h), only when engine retention is configured
- `internal/store`: the `store.Store` interface and the domain structs (`domain.go`) it returns, plus session comparison and narrative; `internal/store/pg` implements it on Postgres, trace and session search included; `internal/store/sqlite` implements it on one SQLite file (#451), the store when `DATABASE_URL` is not set (#453)
- `web/src`: traces list, sessions list/detail, trace detail, payload inspector, failure-first UI
- `sdks/python`: real SDK with batching, retries, trace/span/session helpers
- `engine/`: durable execution runtime (preview) — workflow/activity workers, event-sourced history, replay, projector; `continua-engine` CLI (`serve`, `start`, `signal`, `cancel`, `inspect`)

There are no placeholder packages. Former scaffolds (`internal/proxy`, `internal/ws`, `internal/replay`, the TypeScript SDK stub, the SQLite migration scaffold, and the WebSocket event contract) were deleted; if one of those capabilities is built later, create the package with real code.

## Discovery Rules

- Treat checked-in code as the primary truth.
- Use [docs-site/concepts/](./docs-site/concepts/) to understand repo reality quickly.
- If `openspec/` is present locally, use it for proposals and active change context (note: `openspec/specs/` is currently empty).
- If a doc conflicts with code, trust the code and update the doc if it is part of the task.

## Claude Skill Map

- `continua-backend-dev`: backend, REST/API, store, migrations, engine retention timer
- `continua-debugger-ui`: debugger frontend, trace workspace, traces/sessions pages, settings, theming
- `continua-observability`: trace/span/session/event semantics, ingest lifecycle, rollups, timeline semantics
- `continua-integrations`: Python SDK, contract-driven SDK generation, proxy boundary
- `continua-testing`: test selection and verification strategy

## Core Architecture

### Backend structure
- `cmd/continua/main.go` wires Fx modules from `internal/config`, `internal/store/pg`, `internal/maintenance`, `internal/ingest`, and `internal/api`.
- `internal/api/router.go` mounts:
  - public `GET /api/health`
  - OpenAPI handlers behind the project resolver (and the bearer-token check when `CONTINUA_AUTH_TOKEN` is set)
  - embedded SPA fallback
- `internal/api/middleware/auth.go` checks the optional bearer token. `internal/api/middleware/project.go` resolves the project (`project_id` query, else the `X-Continua-Project` header, else `default`) and injects `project_id` into request context.
- `internal/ingest/service.go` owns the batch claim and the transaction retry; ingest is synchronous only.
- `internal/ingest/processor.go` owns shared validation and DB writes, trace totals included.
- `internal/maintenance` owns the one periodic background goroutine on Postgres: engine retention, at start and then every 24 h. It starts only when `ENGINE_PROJECTION_RETENTION_AFTER` is set. There is no job queue.
- `internal/store` defines the `store.Store` interface (with `WithTx` for a write transaction and `TryLock` for a cross-process lock) and the domain structs in `domain.go`. `internal/store/pg` implements it: it runs sqlc queries and converts their rows, and its `search.go` and `session_search.go` build dynamic SQL for the list filters. `internal/store/sqlite` is the SQLite implementation; its package comment lists how it differs from Postgres. Production code in `internal/api`, `internal/ingest`, `internal/maintenance`, `internal/otlp`, `internal/store` and `internal/tools` must not import pgx, modernc.org/sqlite, the sqlc packages, `internal/store/pg` or `internal/store/sqlite`: the depguard rule `store-boundary` in `.golangci.yml` checks it. Tests and the engine control plane are excepted: `internal/enginecontrol` and the five `internal/api/engine_*.go` files listed in the rule use the concrete `*pg.Store` until the engine moves to its own store in Phase 3 (#475).

### Frontend structure
- `web/src/pages/TracesPage.tsx`: URL-driven trace filters and pagination
- `web/src/pages/TraceDetailPage.tsx`: failure-first debugger layout
- `web/src/pages/useTraceTimeline.ts`: paginated timeline bootstrap + polling
- `web/src/pages/EngineRunsPage.tsx`: the runs of the server's engine: the journal runs (`web/src/pages/journalRuns/`, over `/v1/runs`, with the fork actions of a step, Release and the gate dialog, #593, and the undo dialog and checklist, `UndoDialog.tsx` and `RunUndo.tsx`, #604) on SQLite, the Go workflow console (`engineRuns/`) on Postgres
- `web/src/pages/ApprovalsPage.tsx`: the pending gates of all runs of the project, decided in place or with the gate dialog of the run page (#597)
- `web/src/components/PayloadInspector.tsx`: interactive JSON viewer
- `web/src/components/Timeline.tsx`: merged explicit/synthetic events
- `web/src/components/SpanTree.tsx` and `SpanDetail.tsx`: tree navigation and payload/context details

### Data model reality
- `projects` scope all data; each request resolves to exactly one project.
- `ingest_batches` is a `batch_key` dedupe table (`id`, `project_id`, `batch_key`, `created_at`).
- `sessions` use internal UUIDs plus `external_id`.
- `traces` use internal UUIDs plus external `trace_id`.
- `spans` use internal UUIDs plus external `span_id`; tree links use external `parent_span_id`.
- `span_events` store explicit events; the timeline API merges them with synthetic span lifecycle markers.

## Contracts And Generation

### Sources of truth
- REST: `contracts/openapi/openapi.yaml`
- SQLC inputs: `db/platform/queries/*.sql` (Postgres), `db/platform/queries/sqlite/*.sql` (SQLite, #450) and `db/platform/queries/engine/*.sql` (the engine v2 journal, #457)

### Required generation step
Run `make generate` after changing:
- OpenAPI
- SQLC queries or config
- migrations that affect generated code expectations

### Generated files
Never hand-edit:
- `contracts/openapi/openapi.bundle.yaml`
- `contracts/generated/go/server_gen.go`
- `contracts/generated/typescript/api.ts`
- `internal/api/server_gen.go`
- `db/gen/go/platform/*`
- `db/gen/go/platformsqlite/*`
- `db/gen/go/enginesqlite/*`
- `internal/tools/registry_gen.go`

Note: `make generate` copies the generated Go server code into `internal/api/server_gen.go`, and `tools/toolgen` writes `internal/tools/registry_gen.go` from the operations that `openapi.yaml` marks with `x-continua-tool`.

## Current API Surface

OpenAPI currently defines:
- `POST /v1/ingest` (synchronous: a 2xx means the data is committed; there is no batch status endpoint)
- `POST /v1/traces` (OTLP/HTTP trace export)
- `GET /api/projects`, `POST /api/projects`, `PATCH /api/projects/{id}`, `DELETE /api/projects/{id}`
- `GET /api/traces`
- `GET /api/traces/{id}`
- `GET /api/traces/{id}/spans` (no payloads)
- `GET /api/traces/{id}/spans/{span_uuid}/payload`
- `GET /api/traces/{id}/events`
- `GET /api/sessions`
- `GET /api/sessions/{id}`
- `GET /api/sessions/{id}/narrative`
- `GET /api/sessions/{id}/compare`
- `/v1/engine/*`: engine control (always on; the contract is not frozen)
- the engine v2 endpoints (#583), SQLite only: the executors (`POST /v1/executors`, `GET /v1/executors/{id}` and `/attach`, #460), the runs (`POST` and `GET /v1/runs`, `GET /v1/runs/{id}` (without values with `include_values=false`), `/digest` and `/steps/{seq}`, `POST /v1/runs/{id}/finish` and `/cancel`), the calls (`POST /v1/runs/{id}/calls:begin`, `/calls/{seq}:complete`, `/calls/{seq}:abandon`, `/v1/calls:resolve`), the tool catalogs (`PUT` and `GET /v1/runs/{id}/tool-catalogs/{server}`, #150), `GET /v1/payloads/{sha256}` (#455) and the gates (`GET /v1/gates`, `/count`, `/{id}`, `/{id}/wait`, `POST /v1/gates/{id}/decision`, #588) and the forks (`POST /v1/runs/{id}/fork`, `/release` and `/bind`, #592) and the undo plan (`GET` and `POST /v1/runs/{id}/undo`, `/undo/{seq}:done`, #602) and the executor poll (`POST /v1/executors/poll`, #603). With `undo_after`, a fork answers `409 undo_not_ended` until the undo of the later writes of its source has ended (#605)

If a task assumes trace create/update endpoints, score CRUD, WebSocket endpoints, or replay endpoints already exist, verify first. They do not today.

## Config Reality

- Live config is env-only through `internal/config/config.go`.
- Nothing is required. Without `DATABASE_URL` the data is in `$CONTINUA_HOME/continua.db` (default `~/.continua`) and every `/v1/engine/*` request answers `501 engine_unavailable`; with it, the data is in Postgres and the server serves the engine control plane.
- Common optional vars: `HOST` (default `127.0.0.1`), `PORT`, `CONTINUA_AUTH_TOKEN` (required for a non-loopback `HOST`), `CONTINUA_ALLOWED_HOSTS`, `LOG_LEVEL`, and the `ENGINE_*` retention, lease and start grace settings
- There is no API key. On a loopback bind no request needs a credential; with `CONTINUA_AUTH_TOKEN` set, every API route except `GET /api/health` needs `Authorization: Bearer <token>`.

## Database Rules

- The platform runs on SQLite by default and on Postgres when `DATABASE_URL` is set (#453). The engine runs only on Postgres until Phase 3 (#462).
- Two stores, one rule (#454). From #453 until #462 the platform has two stores: SQLite (the default) and Postgres (with `DATABASE_URL`, which the engine needs). In that period: add no new store features; a bug fix goes to both stores; each store change changes both stores, or its PR says why not. If Phase 3 slips more than 3 weeks, release with "engine needs Postgres" and continue. Remove this rule when #462 merges.
- Existing migrations are immutable.
- Create new migrations with `make migrate-create name=<description>`.
- The SQLite platform schema is `db/schema/0001_init.sql`, applied by `internal/store/sqlite.Open`. `internal/store/sqlite` implements `store.Store` on it (#451); `cmd/continua` wires it when `DATABASE_URL` is not set (#453). Once a release ships a `db/schema/` file it is immutable: change the schema in the next `NNNN_<name>.sql`.
- The engine v2 journal (#457) is the `engine_*` tables in the same SQLite file. Their schema is `db/schema/engine/`, with its own `engine` row in `schema_versions`; the first journal write creates them, a read never does. `internal/engine/journal` is the only code that reads or writes them. `internal/engine/supervisor` (#460) runs it in the server: the first engine write or executor attachment starts it and takes the owner lock, so one process per SQLite file writes the journal. The owner deletes the payloads that no run, step or gate references, when the engine starts and then every 24 hours (#684). Handlers write through `Supervisor.WithTx` and read through `Supervisor.Journal`, which migrates older engine tables first. Journal writes that wait at the same time commit as one group, so a `WithTx` body does no I/O and waits for nothing: prepare payloads before it. `internal/engine/calls` (#455) has the rules of runs and calls: begin, resume after a crash, complete. A step becomes `running` only for an executor that is live in the same transaction, and a write that may have run never gets `execute` again. `internal/engine/shim` (#150) is `continua mcp wrap`: a client of these endpoints that never opens the SQLite file, and passes every message except `tools/call` as the bytes that came. Its `tasks.go` (#598) answers a call that waits for a decision with a handle of the MCP Tasks extension, when the request takes tasks; the poll of the agent claims the approval, and the state is in the journal (`internal/engine/calls/task.go`). Its `front.go` is the Streamable HTTP front of the server, `/mcp/{server}` and `/mcp/r/{run_key}/{server}` (#585): each front session runs the same shim code, as one executor and one pass, in the server process. `continua run` (#584) makes one run of an agent: each call finds its run by the resolve order of `/v1/calls:resolve`, and a pass is one life of the agent process, the same for all its MCP sessions. `internal/engine/gates` (#588) decides gates: the first decision wins, the same `decision_id` again changes nothing, a decision reads the gate in the transaction that writes it, and expiry is checked on read (the owner also records it when it is due, to end the span); each gate has a child span of its step's span, which the journal writes with the gate (`journal/gate_spans.go`, #599); `GET /v1/gates/{id}/wait` wakes on `Supervisor.GateChanges`, which a `WithTx` that changed a gate closes. In a replay run (`mode: replay`, #590), `internal/engine/calls/replay.go` matches each new call to the recorded steps of the source run: a hit gets the recorded outcome, a write that misses while the set has steps left waits on a divergence gate, a read or model call runs as a diverged step, and a call after the set is used up runs live; a run keeps the policy version that was active when it was made (a replay keeps its source's), and its `ignore_args` leave paths out of the argument hash, also of MCP calls (#753): a begin says by which paths its caller keyed the call (`ignore_args`), and one keyed by others gets `409 run_changed` with the right ones and does nothing, so the shim always holds and counts by the key of the server. A run whose first MCP call came from a caller that does not send them, or that is older than this, keys its MCP calls by all their arguments (`engine_runs.mcp_ignore_args`). `internal/engine/calls/fork.go` (#592) makes replay runs: `POST /v1/runs/{id}/fork` creates an `armed` run with `mode: replay`, the source's policy version, `replay_through_seq` and overrides (one recorded result each, served once by the same hit); `release` drops the rest of the set; `bind` and `continua run --fork R [--through N]` bind a process to it. A fork without `through_seq` replays the source's steps at the fork. A run stays armed until a shim or a call binds it, and while it is armed a write of a shim with no fixed run (no `CONTINUA_RUN_ID` of its project, no `continua run` in its chain, no run key) to a server of its replay set waits on an approval gate in its own run, whose `origin_run_id` is the fork; a fork whose source was deleted, or whose `continua run --fork` process is gone (`internal/engine/proc`), holds nothing, and one that got no process for an hour holds only a write that equals a step of its set; a fork with a `capture_group` takes the next new run of that group. A `use_recorded` decision consumes the recorded step that it picks. Before a new step runs, `internal/engine/calls/verdict.go` (#595) applies the policy version of the run: `deny` makes a failed step, `require_approval` opens an approval gate, and a call has at most one gate, so a divergence, armed or in_doubt gate stands for the approval too. An approval with a `scope` of `run_tool_args` or `run_tool` lets later calls of its run run without a gate (`approvedInRun`), and one with `edited_args` runs these as `effective_input` when the policy does not deny them (#596). The effect of an MCP tool is a write, unless a rule or the `readOnlyHint` of a trusted server says read; the shim sends that hint only from a current `tools/list`. A waiting call is held by the shim (`shim/wait.go`, #589) for the `hold_for` of the run's policy, else 9 min for Claude Code over stdio and 50 s for others, outside of its queue; at the end it withdraws the call and the agent hears to repeat it. The next equal call adopts the gate (`calls/adopt.go`) when its holder gave up or is gone after the start grace: an MCP call from any run and project, an SDK call and a divergence gate only in their run; a gate without a decision only when the call needs one itself. Abandoning a claimed call gives the approval back. `internal/engine/undo` (#602) plans the undo of a run: `POST /v1/runs/{id}/undo` lists the chosen writes in the reverse of their completion order and queues one compensation for each, a `pending` step of kind `undo` in the same run with `compensates_seq`. The item of a step is one row of `engine_undo_items`; its state is not stored, it follows from the step, its compensation and what the user said (`/undo/{seq}:done`). The plan waits at the first item that failed, is manual or in doubt. An executor asks for the next compensation with `POST /v1/executors/poll` (#603, `run.go`): a shim or a session of the front on the connection of its agent (`internal/engine/shim/undo.go`), or `continua engine undo`, which starts the server of the run (`shim/compensator.go`). It gets only one whose upstream and `cwd` are those of the run. A compensation that got lost runs again with the same key when it is idempotent, three times at most, or else waits on an `in_doubt` gate, whose decision takes effect at once. The journal has the hash of an upstream as an HMAC with the key in `engine-upstream.key`, beside the SQLite file. A compensation of the server `sdk` runs in the program itself, with `on_failure="undo"` (`sdks/python/src/continua/_undo.py`, #609).

## Workflow Patterns

### Backend API change
1. Edit `contracts/openapi/openapi.yaml`
2. Run `make generate`
3. Implement/adjust handlers under `internal/api`
4. Add or update store/query code if needed
5. Map DB types to API types in `mapper.go`
6. Add tests in the touched package

### DB/query change
1. Edit or add SQL under `db/platform/queries/`
2. Add migration if schema changes
3. Run `make generate`
4. Add the method to the `store.Store` interface in `internal/store` and implement it in `internal/store/pg` and `internal/store/sqlite`
5. Update handlers/services
6. Add DB-backed tests

### Ingest or retention change
1. Keep handler changes in `internal/api/ingest_handlers.go`
2. Keep orchestration in `internal/ingest/service.go`
3. Keep validation/write-path logic in `internal/ingest/processor.go`
4. Keep periodic background work in `internal/maintenance`

### Web change
1. Prefer typed API access through `web/src/api/client.ts`
2. Preserve URL-driven state patterns already used on traces and trace detail
3. Remember the timeline is polling-based today, not WebSocket-driven
4. Add Vitest coverage for new UI logic when practical

### Python SDK change
1. Check whether the change is contract-driven or SDK-only
2. If contract-driven, update OpenAPI first and run `make generate`
3. Keep batching/retry behavior in `client.py` and `batch.py`
4. Keep context logic in `trace.py`, `span.py`, `session.py`
5. Run `cd sdks/python && uv run pytest`

## Testing

Useful commands:

```bash
make dev-server
make dev-web
make generate
make lint
make test
go test ./internal/api/...
go test ./internal/ingest/...
go test ./internal/store/...
go test ./internal/maintenance/...
pnpm --filter web test
cd sdks/python && uv run pytest
```

Notes:
- Many backend tests use a real Postgres database through `internal/testutil`, even without the `integration` build tag. They skip unless `TEST_DATABASE_URL` is set. The store, ingest and API suites run on SQLite by default and on Postgres with `CONTINUA_TEST_STORE=postgres` (`make test-go-postgres`).
- Do not assume a package has clean unit-test isolation; read the tests first.

## Review And Safety

- Never fix failures by deleting tests or bypassing checks.
- Never edit generated files directly.
- Never assume placeholder packages are a supported extension point just because the directory exists.
- Prefer updating docs and skill guidance when you discover repo drift instead of encoding the wrong assumption into new code.
