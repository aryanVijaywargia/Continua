<!-- OPENSPEC:START -->
# OpenSpec Instructions

These instructions are for AI assistants working in this project.

If `openspec/` is present in the working tree, open `@/openspec/AGENTS.md` when the request:
- Mentions planning or proposals (words like proposal, spec, change, plan)
- Introduces new capabilities, breaking changes, architecture shifts, or big performance/security work
- Sounds ambiguous and you need the authoritative spec before coding

`openspec/` is gitignored: it's the internal product-development record, present only on the maintainer's local checkout. External contributors will not have it; fall back to checked-in code and [docs-site/](./docs-site/) as the authoritative sources.

Keep this managed block so 'openspec update' can refresh the instructions.

<!-- OPENSPEC:END -->

# Repository Guidelines

## Current Repo Baseline
- Treat the checked-in code as the primary truth. Historical phase docs and some older architecture docs drift from the current implementation.
- Continua is a single-user local tool: one `continua` binary applies the migrations at start and serves the API and the embedded console. It stores its data in SQLite at `$CONTINUA_HOME/continua.db` (default `~/.continua`). With `DATABASE_URL` it uses Postgres instead, which the durable engine needs until Phase 3 (#462); without it every `/v1/engine/*` request answers `501 engine_unavailable`.
- Continua has two runtimes. (1) Observability platform (production-shaped): synchronous REST ingest -> SQLite (default) or Postgres persistence -> REST read APIs -> embedded React debugger operator console. (2) Durable execution engine (preview): the `continua-engine` worker runtime executes Go-defined workflows end-to-end (activities, timers, signals, child workflows, cancellation, continue-as-new) with event-sourced history and crash-recovery replay, projecting run state into the platform tables.
- For current-state architecture, start with [`docs-site/concepts/`](./docs-site/concepts/) (overview, data-model, traces-spans-sessions, events, ingest-lifecycle).
- Use the checked-in code, contracts, and migrations as the authoritative current-state baseline.
- `docs/DEBUGGER_PLATFORM_BASELINE.md` and `docs/PHASE5_CURRENT_STATE_REPORT.md` are gitignored historical context. Use them only if present locally.
- If `openspec/` is present locally, it is useful for active proposals and archived work but not a complete source of current-state specs (`openspec/specs/` is empty).

## Documentation Status Convention
- `Current`: authoritative, repo-verified guidance for the current checkout.
- `Historical`: preserved context or archaeology; do not treat it as the current architecture contract.
- `Active change`: material under `openspec/changes/` if present locally; useful for intent/history, but not current-state truth by itself.

## Implemented Vs Scaffolded
- Active backend packages: `internal/api`, `internal/ingest`, `internal/maintenance`, `internal/store`, `internal/config`, `internal/web`.
- Active frontend areas: `web/src/pages`, `web/src/components`, `web/src/utils`, `web/src/hooks`.
- Active SDK: `sdks/python`.
- Durable engine (`engine/`): a working preview runtime — workflow/activity workers, event-sourced history, replay, projector, and the `continua-engine` CLI. Caveats: Go-only workflow authoring; user workflows run in a Go program that embeds `engine/pkg/runtime` (template `engine/examples/worker-template`, guide `docs-site/guides/run-your-own-workflows.mdx`), and there is no dynamic definition loading; `continua-engine serve` and `start` use only the built-in demo definitions (`start` on a fixed demo project); the `/v1/engine/*` REST control plane is always on (no setting or preview header) but its contract is not frozen.
- There are no placeholder packages. The former scaffolds (`internal/proxy`, `internal/ws`, `internal/replay`, the TypeScript SDK stub, the SQLite migration scaffold, and the WebSocket event contract) were deleted. If one of those capabilities is built later, create the package with real code.
- Do not describe platform trace-replay execution (re-running recorded traces against new code or model versions), a live WebSocket runtime, proxy capture, a TypeScript SDK, or framework adapters as implemented unless you have added that code in the current task; no platform package exists for them. Do not confuse that with engine crash-recovery workflow replay, which is implemented in `engine/internal/workflow/replay.go`. Describe the durable engine as a working preview — not as production-ready, and not as unimplemented.

## Source Of Truth
- REST contract: `contracts/openapi/openapi.yaml`.
- Platform DB schema truth: `db/platform/migrations/postgres/` and `db/platform/queries/`.
- Runtime behavior truth: `cmd/continua`, `internal/`, `web/`, `sdks/python/`.
- Shared agent reference: `.codex/references/decisions.md`.

## Project Structure
- `cmd/continua`: Cobra entrypoint for `serve` (also the default with no subcommand; applies the platform migrations at start; `--open` opens the console in the browser; without `PORT` it takes the next free port when another program holds 8080, and with `PORT` it fails), `demo` (loads the embedded sample traces in `cmd/continua/demodata` into project `demo` through the ingest service; a second run adds nothing; `--coding` reads the made-up sessions of `internal/agentlog/samplekit` into `coding.db` instead), `doctor` (version, data path and size, schema versions, port and engine status; writes no data; `--report` prints counts about the coding agents section instead, with no name or text from a history), `reset` (deletes the SQLite file, `coding.db` when there is one, and their WAL and shared-memory files after a y/N prompt or `--yes`, keeps the write-lock file, and refuses while any connection has the file open), `export <trace>` (writes one trace with its spans, events, session and project to a new SQLite file in the same schema), `tools` (`list` and `call` the read tools of `internal/tools`; it opens the store read-only and never migrates), `mcp wrap` (runs an MCP server for an agent, or connects to one with `--url`, and journals each `tools/call` in a running Continua server; `internal/engine/shim`), `mcp add|list|remove` (the HTTP MCP servers that agents reach through the server at `/mcp/{server}`, in `mcp-servers.json` in `CONTINUA_HOME`; `internal/engine/upstreams`), `run -- <cmd>` (runs an agent as one run that the shims under it join, and passes the terminal, signals and exit code through; the same package), `engine policy apply|show|test` (the policy of the engine, over HTTP to the running server; `internal/engine/policy`), the hidden maintenance commands `migrate` and `repair-totals`, and `version`. `reset` and `export` work on the SQLite store only.
- `internal/ai`: the AI preview (`CONTINUA_AI_PREVIEW=1`): model settings, keys and consent, with `llm` (the two model APIs), `redact` (secrets and personal data) and `agent` (the loop that answers a question with the read-only tools). Each event of a run is one `ai_steps` row, stored before a client gets it, and `internal/api/ai_stream.go` sends those rows as server-sent events. Nothing of it runs before the first `/api/ai` request. Tests script the model with `internal/ai/llm/llmtest` and never call a provider. The build tag `aifake` puts such a model in a test binary (`fake_model.go`); a release build has none of it.
- `web/src/components/ai`: the chat parts of the console (run stream, answer, evidence chips, composer, setup card). The text of a model is untrusted: `AIAnswer.tsx` renders it as React elements with no HTML, image or link, `markdown.ts` bounds the parser, and only a citation with an `evidence` event becomes a chip.
- `internal/tools`: the tool registry generated from OpenAPI, and the dispatcher that calls a tool on the API router in-process, in one project, and shapes the result for a model (size cap, deep links, untrusted payloads).
- `internal/api`: OpenAPI-backed handlers, auth middleware, mappers, router, timeline helpers.
- `internal/digest`: the trace digest and the payload text helpers (find, grep, windows) behind the trace read tools. Its analyses port `web/src/utils/failureAnalysis.ts`, `retrySafety.ts` and `waitStallAnalysis.ts`; change both sides together, with a fixture in `internal/digest/testdata/parity` that the Go and Vitest parity tests run. `run.go` is the digest of an engine v2 run (#617): its golden files are in `internal/api/testdata/run_digest`, and `go test ./internal/api -run TestRunDigestGolden -update` writes them.
- `internal/agentlog/samplekit`: made-up session histories of coding agents with an answer sheet, for the tests of the reader and the store of the coding agents section. Real sessions, paths, names or counts never go into the repository. The routes `/api/coding/*` have handlers in `internal/api/coding_*.go`: they read through `coding.Service.View` and never write SQL.
- `internal/ingest`: ingest request DTOs, validation, synchronous orchestration, shared write path.
- `internal/maintenance`: the engine retention timer, once at start and then every 24 h; it starts only when `ENGINE_PROJECTION_RETENTION_AFTER` is set.
- `internal/coding` (branch `coding-agents`): the file of the coding agents section, `$CONTINUA_HOME/coding.db`, and the user's decisions about it (consent, hide the text, delete everything). The file has no platform table, exists only with the consent, and is not part of `store.Store`: no search, tool or export of the platform opens it, and over MCP only the tools about coding agents. Private text is masked and cut before it is stored, and is only in the tables `texts`, `commands` and `repositories`. A message that several sessions have, because one continues another, counts in one of them (`owner.go`); totals are computed from the steps after each change, never added up. `problems.go` finds the two problems that need the order of the steps, a last check that failed and a command that failed again and again; `said.go` finds the last answers to a prompt that say that the tests pass, and what the last test run before each showed (`said_passed`): a fact of the session and, from two sessions on, a habit. It would rather miss one than blame an agent wrongly, so `claim.go` knows the few forms of such a sentence and no others, a word about trouble in a sentence about tests ends the search, and a call that can have run a test (`shell.Line.CanTest`), a prompt that can say so, or work that no call shows (`work_elsewhere`) makes the answer `unknown`, and only `failed`, `no_tests` and `not_run` count. `spending.go` says what the tokens of each answer were for (the start of the session, the conversation again, text that the cache had lost, new text, output, subagents). The parts add up to the stored tokens and to the estimated cost, and a claim about them needs a price and names a share of the cost, never "tokens saved" or a plan limit. When `Update.totals` finds something else in the same steps, raise `totalsVersion` in `cost.go`, so that stored sessions get it too. `importer.go` reads the files while the server runs and the user allows it: every 2 s those that changed in the last day and new ones, every minute all; the rows of a part of a file and the offset after it commit together, and a file that was written again takes the place of its old rows in one transaction. `shell` says what a command and its output show: the program, a check with its verdict, a class of error. `project.go` says which project a folder belongs to: the main copy of its Git repository for a worktree or a subfolder, else the folder itself, and none for a home folder. A project is also a row of `repositories`, never one of another project, and the answer stays when the folder is deleted, also when another repository has its place later. The user allows an agent with all its sessions, or one project (`project_consents`, `Permission`): then only the files whose session was in that project are read past the lines that name the folder, and each write asks again, so a permission that is taken back stops a reader in another process too. `checkup.go` keeps what each check-up of a project found, by claim id, so that the next one says what is new. What the user said about a finding stays under the id of its folder until it is answered again, so the id of a folder stays as long as its project. `same.go` tells two projects with one name apart (`Repository.Parent`, or `LastUsed` once the path is gone) and asks whether two of them are one: a folder that was moved, or two copies with one address on a server (`remote.go`, stored only as a hash; Codex writes it in its files, for the others Continua reads the folder's `.git/config`). Only the user joins them (`AnswerSame`), the rows stay as they are, and `Separate` undoes it. `nameProjects` puts each session in the project that it counts for, and a query that groups by project in SQL needs the view `joined_projects`. A permission for one of them is one for all. Old text takes the path of a project with it but not its name; `hide_text` takes both. Looking at a folder waits at most half a second, and `FindProjects` looks again at all of them at the start and once a day. It also finds two names of one folder on a Mac, and never lists a parent folder for that: macOS would ask the user about Documents. `filter.go` has the one `Filter` (projects, agents, machines, period) that every list and number takes, and `Session.HasProblem` is the one meaning of a session with a problem. The table `activity` has what each session did per quarter of an hour and model, with no text; `Update.totals` writes the rows of a session again, and the charts (`quarters.go`, `answers/chart.go`) read only it, so that a period of years stays fast. A new number for a chart belongs in a column there, not in a query over the steps. A quarter, because the days of some zones start at a half hour. `work.go` says how long an agent worked: a pause in a request counts for at most 5 minutes and one step for at most 10, in the session, its requests and the overview alike. `findings*.go` finds what came back in one repository with one agent, from the stored rows on each read (kept by `found.go`), and `finding_answers` has what the user said about them. `Decide` takes one decision for many findings and habits, all or none, and corrects the kept findings in place of a new search. A finding never advises a way around a call that was blocked, denied or not permitted. Work that was refused in one session is no advice anywhere in its project, also inside another command (`shell.Line.SharesWork`). One exception (`refused.go`) lets a project with hooks have suggestions again: a hook refuses a line for its words and still decides about the next one, so a commit, a `git add` and a check that a hook refused can be in a `repeated` finding again after each passed in 3 later sessions of the same agent. `shell/everyday.go` reads the whole line for it and knows only what is allowed: a name or an option that it does not know, a variable or a redirect makes the line no everyday work, and so does a file that can be the refused one under another name. Do not add to it what can delete, install or publish something. Beside such work a chain has only lines that `IsHarmless` knows, because any other step can switch off the hook. What a person or the system refused, and a command in the place of another one, keep the strict rule. `habits.go` finds in the same reading what came back without a better way in the histories: commands that fail or are refused, large results, full contexts, and skills and MCP servers that fail or that nobody uses. `Truth` says whether something is still so, and `unknown` when the last sessions do not show it. `answers` puts both into claims, fixed sentences with counts, dates and proof, and makes the overview; the pages and the tools for the agents both ask it, so write no such sentence anywhere else. `Grouped` makes one suggestion of all claims that ask for the same change. Its test `TestFacts` reads the made-up projects of `samplekit.WriteFacts` and wants each planted fact, no trap and no word of another project: a new kind of claim needs a fact and a trap there. `found.go` keeps the result of the search for findings and habits, which reads every command: a page (`DB.Quick`) takes the last one and never waits because an agent wrote something, the search goes on in the background, and the answer says `outdated` until it is done. A write that removes or hides text goes through `DB.write`, which drops the result, and calls `NoteRemoval`, by which other processes see it; one that adds what an agent did uses `DB.add`. `drafts.go` fills fixed templates for a skill or an eval, and no code writes in the folder of an agent. `search.go` finds a text in the stored prompts, answers, inputs and outputs by reading them all: there is no index, because that would be a second copy of the private text. A session that the user deleted is in `deleted_sessions`, so no scan brings it back. Its schema is `db/schema/coding/`, its queries are `db/platform/queries/coding/`, and both files share the opener `internal/store/sqlite.File`.
- `web/src/pages/coding` (branch `coding-agents`): the pages of the coding agents section, with a frame of their own (`frame/`) and the theme `.logbook`. The simple view is the default; the Advanced switch adds the session list, the steps and the tables. The chosen projects, agent and period hold for all pages (`view.ts`), so they are not in the address; the filters of one page are. Pages read data only through `CodingApi`, and `fixture/` is the same API on made-up data, for the tests and the clickable design (`web/design`). What is not built yet has the mark Planned and does nothing.
- `internal/mcpserver`: the MCP servers for a coding agent. The tools about traces come from the contract (`x-continua-tool`). The seven tools about past sessions of coding agents (`coding.go`, `coding_answers.go`, `coding_open.go`, `coding_checkup.go`; `continua mcp serve --tools coding`) are written by hand, because an agent asks other questions than a page: they say what `internal/coding/answers` says, never a sentence of their own about a finding. Only `coding_checkup` writes: the permission to read a project, its sessions and what the check-up found. The permission comes from the user's own answer to a question that the client shows (elicitation); no argument of a tool gives it, so a model cannot. Each call of the others opens `coding.db` read-only (`coding.OpenReadOnly`, which also hides text older than `keep_text_days` that no server has deleted yet, and the text that sessions of two projects share because one went on in another folder: `hiding.go`; what is hidden still counts as refused or used, through the views of `0007_answers.sql`) and answers about the project of the folder that the agent works in. Nothing of another project leaves it: the scope `setup` has only numbers, models and the extensions that this project has too. Each tool has a limit in bytes, and its answer implements `shorten`, which drops what matters least. `TestCoding_Facts` checks the answers against the made-up history of `samplekit.WriteFacts`: a new answer goes into it. No answer names a command in the place of one that was refused (`DB.WasRefused`, also in a session that still runs). A new field with text from a session needs `content_trust` beside it.
- `internal/agentlog` (branch `coding-agents`): the one shape that the histories of all coding agents are read into, and `agentlog.History`, which finds and reads the files of one agent. `claudecode` is the one for Claude Code: it takes what it knows of the undocumented format, counts the rest as unknown, and never keeps thinking, signatures, image data, account ids or raw API requests. `codex` is the one for Codex: `history.go` finds the threads (also the archived and the `.zst` ones) and reads the first line of each file, `calls.go` pairs a call with its output and its item, and `program.go` finds the commands in a program that the model wrote. A command whose result Codex does not write has the mark `no_result`, and no finding counts it. `build` has what the readers share, and `folder` the look at a folder and the files that can be compressed. `price` has the list prices of the models: each stored answer gets an estimated cost, a model that is not in the list has none (never 0), and a changed price needs a new `price.Version` and `price.Date`, which gives every stored answer its new cost without the history files. A change of what a reader finds in the same file needs a new `readerVersion`, which makes Continua read every file again. `samplekit` writes made-up histories with an answer sheet: use it in tests, never a real session.
- `internal/store`: the data-access boundary. It defines the `store.Store` and `store.Tx` interfaces and the domain structs in `internal/store/domain.go`. `internal/store/pg` implements them on Postgres and `internal/store/sqlite` on one SQLite file (#451), the store when `DATABASE_URL` is not set (#453): their methods run sqlc queries (plus custom trace and session search SQL) and return those domain structs. The `internal/store`, `internal/ingest` and `internal/api` tests run on the store that `testutil.NewStore` returns: a temp-file SQLite store by default, the Postgres store at `TEST_DATABASE_URL` with `CONTINUA_TEST_STORE=postgres`. CI runs them on both (#452).
- `db/platform`: Postgres migrations and SQLC query inputs.
- `contracts`: OpenAPI and generated client/server types.
- `web`: Vite React debugger UI.
- `sdks/python`: functional SDK (0.2.0) with batching, retries, and trace/span/session helpers. It takes `project=` (or `CONTINUA_PROJECT`), `CONTINUA_ENDPOINT`, and `token=` (or `CONTINUA_AUTH_TOKEN`); there is no API key. Release wheels also contain the `continua` binary: `hatch_build.py` and `scripts/build_wheels.py` add it, and a plain `uv build` does not need it.
- `engine`: separate Go module implementing the durable execution runtime (preview) — workflow/activity workers, event-sourced history + replay, projector, and the `continua-engine` CLI.

## Architecture Conventions
- Keep handlers feature-split in `internal/api/`:
  - `ingest_handlers.go`
  - `traces_handlers.go`
  - `sessions_handlers.go`
  - `timeline.go`
  - shared helpers in `server_helpers.go` and mapping in `mapper.go`
- Keep ingest orchestration in `internal/ingest/service.go`.
- Keep shared ingest validation and DB write-path logic in `internal/ingest/processor.go`.
- Keep background concerns in `internal/maintenance/`, not in handlers.
- Keep store methods thin: run a sqlc query and convert its row to a domain struct. Use handwritten SQL only where dynamic filtering genuinely requires it, as in `internal/store/pg/search.go`.
- Production code in `internal/ai`, `internal/api`, `internal/ingest`, `internal/maintenance`, `internal/otlp`, `internal/store` and `internal/tools` must not import pgx (`pgtype`, `pgconn` included), modernc.org/sqlite, the sqlc packages `db/gen/go/platform`, `db/gen/go/platformsqlite` and `db/gen/go/enginesqlite`, `internal/store/pg` or `internal/store/sqlite`; it uses the `store.Store` interface. The depguard rule `store-boundary` in `.golangci.yml` fails `make lint` if it does. Tests may use them to seed rows. Only `cmd/continua` wires a store: SQLite without `DATABASE_URL`, Postgres with it. The engine control plane is excepted until the engine moves to its own store in Phase 3 (#475): `internal/enginecontrol` and five engine handler files (`engine_activities.go`, `engine_control.go`, `engine_control_helpers.go`, `engine_health.go`, `engine_mapper.go`) use the concrete `*pg.Store`.
- Never leak store types directly to API responses. Always map through `internal/api/mapper.go`.
- Project scoping is resolved by `internal/api/middleware/project.go`; handlers should pull `project_id` from request context, not from request bodies.

## Contracts, Generation, And Generated Files
- Run `make generate` after changing:
  - `contracts/openapi/openapi.yaml`
  - `db/platform/queries/*.sql`, `db/platform/queries/sqlite/*.sql`, `db/platform/queries/engine/*.sql` and `db/platform/queries/coding/*.sql`
  - `db/platform/sqlc.yaml`
  - platform migrations when they affect generated types
- Generated outputs that must not be edited directly:
  - `contracts/openapi/openapi.bundle.yaml`
  - `contracts/generated/go/server_gen.go`
  - `contracts/generated/typescript/api.ts`
  - `internal/api/server_gen.go`
  - `db/gen/go/platform/*`
  - `db/gen/go/platformsqlite/*`
  - `db/gen/go/enginesqlite/*`
  - `db/gen/go/codingsqlite/*`
  - `internal/tools/registry_gen.go`
- `make generate` copies the generated Go server types from `contracts/generated/go/server_gen.go` into `internal/api/server_gen.go`.
- `make generate` runs `tools/toolgen`, which writes the tool registry `internal/tools/registry_gen.go` from the operations that `openapi.yaml` marks with `x-continua-tool`. The comment above `paths:` in `openapi.yaml` describes the extensions. A tool input must be a flat object, or generation fails.

## Database And Migration Rules
- The platform runs on SQLite by default and on Postgres when `DATABASE_URL` is set (#453). The engine runs only on Postgres until Phase 3 (#462).
- Two stores, one rule (#454). From #453 until #462 the platform has two stores: SQLite (the default) and Postgres (with `DATABASE_URL`, which the engine needs). In that period: add no new store features; a bug fix goes to both stores; each store change changes both stores, or its PR says why not. If Phase 3 slips more than 3 weeks, release with "engine needs Postgres" and continue. Remove this rule when #462 merges.
- This repo is still pre-production. Until the first production release, migrations under `db/platform/migrations/` and `engine/db/migrations/` may be rewritten, renumbered, or squashed if that keeps the pre-release schema history cleaner.
- After the first production release, treat existing migrations under `db/platform/migrations/` and `engine/db/migrations/` as immutable.
- If you rewrite a pre-production migration, update any dependent down migrations, migration smoke tests, generated code, and docs that reference the old numbering or behavior.
- Create new migrations with `make migrate-create name=<description>`.
- The SQLite platform schema is `db/schema/0001_init.sql`, applied by `internal/store/sqlite.Open`. `internal/store/sqlite` implements `store.Store` on it (#451); `cmd/continua` wires it when `DATABASE_URL` is not set (#453). Once a release ships a `db/schema/` file it is immutable: change the schema in the next `NNNN_<name>.sql`.
- The engine v2 journal (#457) is the `engine_*` tables in the same SQLite file. Their schema is `db/schema/engine/`, with its own `engine` row in `schema_versions`; the first journal write creates them, a read never does. `internal/engine/journal` is the only code that reads or writes them. `internal/engine/supervisor` (#460) runs it in the server: the first engine write or executor attachment starts it and takes the owner lock, so one process per SQLite file writes the journal. Handlers write through `Supervisor.WithTx` and read through `Supervisor.Journal`, which migrates older engine tables first. Journal writes that wait at the same time commit as one group, so a `WithTx` body does no I/O and waits for nothing: prepare payloads before it. `internal/engine/calls` (#455) has the rules of runs and calls: begin, resume after a crash, complete. Its `resolveRun` finds the run of a call that names none (#584): the baggage, an equal call whose outcome the pass does not know, the trace, the fixed run of `continua run`, then the connection, with a new run after 10 idle minutes. A step becomes `running` only for an executor that is live in the same transaction, and a write that may have run never gets `execute` again. `internal/engine/shim` (#150) is `continua mcp wrap`: a client of these endpoints that never opens the SQLite file, and passes every message except `tools/call` as the bytes that came. Its `front.go` is the Streamable HTTP front of the server, `/mcp/{server}` and `/mcp/r/{run_key}/{server}` (#585): each front session runs the same shim code, as one executor and one pass, in the server process. It also has `continua run` (`launch.go`) and the process chain (`identity_*.go`). `internal/engine/gates` (#588) decides gates: the first decision wins, the same `decision_id` again changes nothing, a decision reads the gate in the transaction that writes it, and expiry is checked on read; `GET /v1/gates/{id}/wait` wakes on `Supervisor.GateChanges`, which a `WithTx` that changed a gate closes. `internal/engine/calls/fork.go` (#592) makes replay runs: fork (an `armed` run with `mode: replay` and the source's policy version), release and bind, which `continua run --fork R [--through N]` uses. While a run is armed, a write of a shim with no fixed run to a server of its replay set waits on an approval gate that names the fork, unless the fork's source was deleted or its `continua run --fork` process is gone (`internal/engine/proc`). A `use_recorded` decision consumes the recorded step that it picks. `internal/engine/policy` (#594) is the only parser, rule matcher and evaluator of the policy document, and stores its versions: `calls` takes `ignore_args` and `idempotent` from it, and nothing enforces a verdict, an effect or a timeout before #595. `continua engine policy apply|show|test` are HTTP clients of `/v1/policy`. The claim of a decision (`calls/{seq}:claim`) and the endpoints of undo still answer `501 not_implemented`.
- Current important platform tables include `projects`, `ingest_batches` (a `batch_key` dedupe table), `sessions`, `traces`, `spans`, and `span_events`.

## Config Reality
- The live server config is env-only via `internal/config/config.go`.
- No env var is required. Without `DATABASE_URL` the data is in `$CONTINUA_HOME/continua.db` (default `~/.continua`); with it, in Postgres, and the server serves the engine control plane.
- Important optional env vars include `HOST` (default `127.0.0.1`), `PORT`, `CONTINUA_AUTH_TOKEN` (required for a non-loopback `HOST`), `CONTINUA_ALLOWED_HOSTS`, and `LOG_LEVEL`.
- There is no API key. On a loopback bind no request needs a credential. With `CONTINUA_AUTH_TOKEN` set, every API route except `GET /api/health` needs `Authorization: Bearer <token>`.
- A request picks its project with the `project_id` query parameter, else the `X-Continua-Project` header (a new name creates the project), else the `default` project.
- Ingest is synchronous only: a 2xx from `POST /v1/ingest` means the data is committed. There is no async mode and no batch status endpoint.

## Frontend Reality
- The web UI is a Vite SPA embedded into the Go binary through `internal/web/static`.
- Current routes are `/` (redirects to `/traces`), `/dashboard`, `/traces`, `/traces/:id`, `/sessions`, `/sessions/:id`, `/sessions/:id/compare`, `/engine/runs`, `/engine/policy`, `/settings`, `/tools/engine-health`, and `/tools/engine-projections` (redirects to engine health).
- The app uses a shared `AppShell` with primary navigation, route-aware shell chrome, theme controls, and command palette access.
- The `/dashboard` overview is frontend-only and derives its snapshot from the existing trace and span read endpoints.
- The traces page is URL-driven and exposes current backend filters.
- Trace detail is failure-first and uses polling of `/api/traces/{id}/events`, not a live WebSocket subscription.
- Desktop trace detail uses a drawer for trace context; mobile trace detail uses `Summary`, `Execution`, `Timeline`, and `State` top-level tabs.
- `/engine/runs` shows the runs of the server's engine: the journal runs (`web/src/pages/journalRuns/`, over `/v1/runs`, with the fork actions of a step, Release and the gate dialog, #593) on SQLite, and the Go workflow console (`web/src/pages/engineRuns/`) on Postgres, until story 6.1.
- `/engine/policy` (`web/src/pages/PolicyPage.tsx`, #600) edits the policy as JSON text over `/v1/policy`. The text of the user goes out as it is, and `web/src/utils/rawJson.ts` reads the places of problems and warnings, because `JSON.parse` changes large numbers. `policy/VerdictsNotEnforcedNotice.tsx` goes away with #595.
- Session detail and session compare preserve URL-driven state and return navigation.
- Payload inspection, truncation banners, breadcrumb navigation, local tree-rail quick filters, and session drill-down are implemented in `web/src`.

## Testing Expectations
- Add tests for new behavior.
- Go tests live next to code. Tests that need Postgres get a pool from `testutil.TestDB`, which reads `TEST_DATABASE_URL` and skips the test when it is not set. The store, ingest and API suites use `testutil.NewStore` (SQLite by default, Postgres with `CONTINUA_TEST_STORE=postgres`), so `go test ./internal/...` passes with no database. `make test-go-postgres` runs the Go tests on Postgres, the engine API tests included.
- Useful targeted suites:
  - `go test ./internal/api/...`
  - `go test ./internal/ingest/...`
  - `go test ./internal/store/...`
  - `go test ./internal/maintenance/...`
  - `pnpm --filter web test`
  - `pnpm --filter web test:e2e`
  - `make test-web-ai` (the AI features end to end, with a scripted model)
  - `cd sdks/python && uv run pytest`
- Full validation:
  - `make generate`
  - `make lint`
  - `make test`
- `make test-integration` exists for `-tags=integration`, but many current backend tests already use real DB access without that tag: set `TEST_DATABASE_URL` to run them. Read the package tests before assuming a suite is purely unit-level.

## OpenSpec Expectations
- OpenSpec (`openspec/`) is gitignored and only present on the maintainer's local checkout. If not present, skip this section.
- If present, use OpenSpec for new capabilities, breaking changes, architectural shifts, or major performance/security work.
- For implementation against an existing change:
  - read `proposal.md`
  - read `design.md` if present
  - read `tasks.md`
  - implement in task order
- Because `openspec/specs/` is empty, do not assume OpenSpec alone describes the current repo state. Cross-check with code, contracts, migrations, and [`docs-site/concepts/`](./docs-site/concepts/).

## Project-local Codex Context
- Repo-local Codex assets live in `.codex/`. Prefer these over `.claude/` when working from Codex.

### Repo-local skills
- `continua-backend-dev`: current Go platform server, REST/API, sqlc/store, migrations, and the engine retention timer.
- `continua-debugger-ui`: current React debugger UI, app shell, overview, trace workspace, session compare, URL-state patterns, payload inspection, settings, command palette, and theming.
- `continua-observability`: trace/span/session/event model, ingest lifecycle, rollups, timeline semantics, and debugger data surfaces.
- `continua-integrations`: Python SDK, contract-driven SDK generation, and integration-boundary planning.
- `continua-testing`: suite selection, real-DB test patterns, web Vitest coverage, Playwright smoke coverage, and SDK verification.

### How to use repo-local skills
- Open the matching `.codex/skills/<skill>/SKILL.md` when the task fits the skill.
- Load linked `resources/` or `references/` files only when needed.
- Start with `.codex/references/decisions.md` for shared repo rules and current-state boundaries.
- Prefer `continua-debugger-ui` for `web/` product work; use `continua-observability` alongside it when the task changes trace/session/event semantics rather than just UI behavior.

### Codex guardrails
- Do not edit generated files directly; change the source inputs and run `make generate`.
- Follow the repo's pre-production migration policy: migration rewrites are allowed until the first production release, but become immutable after that point.
- Avoid direct `.env*` reads or writes.
- Avoid broad staging commands like `git add .`, `git add -A`, or wildcard staging.
- Format edited Go files with `gofmt` and `goimports` when available.
- See `.codex/references/guardrails.md`, `.codex/references/commands.md`, and `.codex/references/subagents.md` for supporting workflow notes.
