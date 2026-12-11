<p align="center">
  <img src="./assets/banner.svg" alt="Continua: self-hosted durable execution engine with built-in observability for AI agent runs" />
</p>

<div align="center">

  # Continua

  **Self-hosted durable execution engine with built-in observability for AI agent runs.**

  <p>
    <a href="#quickstart"><b>Quickstart</b></a> ·
    <a href="#why-continua"><b>Why</b></a> ·
    <a href="#features"><b>Features</b></a> ·
    <a href="#architecture"><b>Architecture</b></a> ·
    <a href="#python-sdk"><b>Python SDK</b></a> ·
    <a href="https://www.continua.in/docs"><b>Docs</b></a> ·
    <a href="https://github.com/aryanVijaywargia/Continua/issues"><b>Issues</b></a>
  </p>

  <p>
    <a href="./LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-0EA5E9?style=flat-square"></a>
    <img alt="Status: alpha" src="https://img.shields.io/badge/status-alpha-F59E0B?style=flat-square">
    <a href="https://www.continua.in/docs"><img alt="Docs" src="https://img.shields.io/badge/docs-Mintlify-22D3EE?style=flat-square"></a>
  </p>

</div>

---

Continua is a self-hosted **durable execution engine for AI agents, with built-in observability**. It runs agent workflows durably: they survive restarts and crashes through event-sourced history and replay, with activities, retries, timers, signals, and child workflows; and it captures every run as traces, spans, sessions, and events you inspect in an embedded React debugger. Self-hosted on your own infrastructure: a Go platform server plus the `continua-engine` worker runtime, sharing one Postgres.

Two pillars, one Postgres. The **observability** path (REST ingest, Postgres storage, read APIs, the failure-first debugger, and the Python SDK) is production-shaped: trace runs, inspect spans and payloads, compare session attempts, and keep enough durable state to understand why an agent failed, stalled, retried, or diverged. The **durable engine** runs Go-defined workflows end-to-end today (preview); see the [roadmap & status](./docs-site/roadmap.mdx) for exactly what's shippable versus preview.

<p align="center">
  <img src="./assets/screenshots/debugger-hero.png" alt="Continua debugger: failure-first trace view with execution waterfall and span detail" />
</p>

## Quickstart

You need Go, Node with pnpm, and a Postgres 16 database. The `DATABASE_URL` below assumes a `continua` user with password `continua` and a `continua` database.

```bash
git clone https://github.com/aryanVijaywargia/Continua.git
cd Continua
pnpm install --frozen-lockfile
make build   # builds the web UI, then bin/continua with the UI embedded

export DATABASE_URL="postgres://continua:continua@localhost:5432/continua?sslmode=disable"
./bin/continua demo   # loads sample traces into the "demo" project
./bin/continua
```

`continua demo` loads three sample agent traces into the `demo` project and prints the link to them. A second run adds nothing. `continua` applies migrations at start and serves the console and the API at:

```text
http://127.0.0.1:8080
```

The server binds `127.0.0.1` by default and needs no credential there. Requests without an `X-Continua-Project` header go to the `default` project, which the server creates at start.

Send sample traces (needs Python and uv):

```bash
make e2e
```

To listen on another address, set `HOST` and `CONTINUA_AUTH_TOKEN`. The server refuses to start on a non-loopback address without a token, and then every API route except `GET /api/health` needs `Authorization: Bearer <token>`. The console pages load without the token; the console asks for it on the first `401` and keeps it for the browser tab.

## Why Continua

Agent failures are rarely a single log line. The useful context is usually spread across model calls, tool calls, retries, state changes, branch decisions, and session-level attempts. Continua gives that context a durable home and a debugger built for investigation, not just dashboards.

It's most useful when you need to answer: what failed first, what changed during the run, why a particular branch was taken, how two attempts differed, and whether an ingest batch has been processed yet.

## Features

![Continua features at a glance](./assets/diagrams/feature-strip.svg)

- **Durable execution engine (preview)**: run Go-defined agent workflows that survive restarts and crashes: event-sourced history + replay, activities with retries/backoff, timers, signals, child workflows, cancellation, and continue-as-new. Driven by the `continua-engine` worker runtime and projected into the debugger. See [Roadmap](./docs-site/roadmap.mdx) for preview scope.
- **Trace debugger**: span tree, execution waterfall, selected spans, payload inspection, breadcrumbs, truncation banners, and merged timeline events.
- **Session workflows**: browse sessions, open session detail, read the experimental narrative summary, and compare baseline vs. candidate traces from the same workflow.
- **Durable ingest path**: per-project ingest selected by the `X-Continua-Project` header, idempotent batches via `batch_key`, sync ingest, opt-in async ingest (`X-Continua-Async-Version: 2`), and batch polling.
- **Background processing**: River workers handle async ingest and payload cleanup. Trace totals are written in the ingest transaction.
- **Embedded operator console**: the Vite React app is built into `internal/web/static/` and served by the Go binary. Includes a `⌘K` command palette, dark/light/system theming, and URL-driven filter state.
- **Projects and auth**: projects are created on first use by name (`X-Continua-Project`) or through `POST /api/projects`, with list, rename and delete endpoints. On a loopback bind the server needs no credential; on any other bind it requires one bearer token from `CONTINUA_AUTH_TOKEN` (see [projects & auth](./docs-site/concepts/projects-and-auth.mdx)).
- **Engine runs console**: `/engine/runs` lists durable engine runs, surfaces pending activity and inbox work, and exposes signal / suspend / resume / cancel / terminate against the engine control endpoints (preview).
- **Python SDK**: `trace`, `span`, `session`, `event`, batching, retries, and async polling live under `sdks/python`. SDK also exports engine-control helpers for the preview engine surface; see [Roadmap](./docs-site/roadmap.mdx) before relying on them in production.
- **Typed events**: Continua emits 11 event kinds (`log`, `error`, `exception`, `message`, `metric`, `custom`, `state_change`, `decision`, `effect`, `wait`, `snapshot_marker`); see the [events concept guide](./docs-site/concepts/events.mdx).

![Implemented event types](./assets/diagrams/event-types.svg)

## Architecture

![Continua runtime architecture](./assets/diagrams/runtime-architecture.svg)

```mermaid
flowchart LR
  client["Python SDK or custom client"]
  ingest["REST ingest"]
  postgres[("Postgres")]
  jobs["River background jobs"]
  readapi["REST read APIs"]
  ui["Embedded React debugger"]

  client --> ingest --> postgres
  postgres --> jobs --> postgres
  postgres --> readapi --> ui
```

A request hits the ingest API, gets validated and batched (sync or async), and lands in Postgres. Each ingest transaction also writes the trace totals. River workers process async batches and run cleanup. The debugger reads everything back through REST and polls `GET /api/traces/{id}/events` for live trace detail. There is no live WebSocket runtime in the current checkout.

Alongside the platform server, the **`continua-engine` worker runtime** executes durable workflows: it claims runs, drives activities / timers / signals, and replays event-sourced history to recover across restarts, then projects run state back into the same Postgres so the debugger's engine-runs console can read it. Workflow execution is preview: Go-defined workflows, driven through the always-on `/v1/engine/*` control plane. See the [engine concept guide](./docs-site/concepts/engine-foundation.mdx).

![Continua ingest flow](./assets/diagrams/ingest-flow.svg)

Stack: Go 1.25+ (Chi, Fx), PostgreSQL 16+ (sqlc), River for jobs, Vite/React/TypeScript with TanStack Query for the UI, OpenAPI 3 contracts driving generated Go/TS/Python types.

![Continua data model](./assets/diagrams/data-model.svg)

External IDs (`trace_id`, `span_id`, `parent_span_id`) are the SDK-facing identifiers; timeline responses merge stored events with synthetic span lifecycle markers.

See the [architecture overview](./docs-site/concepts/overview.mdx) for the full storage model and ingest flow.

## Python SDK

Install:

```bash
pip install continua-sdk
```

Create a trace:

```python
from continua import Continua, span, trace

Continua.init()  # http://localhost:8080, project "default"


@trace(name="agent-run")
def run() -> None:
    with span("plan") as s:
        s.set_input({"goal": "summarize doc"})
        s.set_output({"plan": ["read", "summarize"]})


run()
```

> [!IMPORTANT]
> True async ingest is not read-after-write. If your code reads ingested data immediately after writing it, use `ingest_mode="sync"` or call `client.wait_for_batch(batch_id)` before reading.

See [`sdks/python/README.md`](./sdks/python/README.md) for SDK-specific usage and development commands.

## REST API

The full REST contract lives in [`contracts/openapi/openapi.yaml`](./contracts/openapi/openapi.yaml). On a loopback bind no route needs a credential; with `CONTINUA_AUTH_TOKEN` set, every route under `/api/` and `/v1/` except `GET /api/health` needs `Authorization: Bearer <token>`. The 5 MB request-body cap applies to `/v1/ingest`.

## Configuration & development

The platform server is configured via environment variables read by [`internal/config/config.go`](./internal/config/config.go). `DATABASE_URL` is required. See the [installation guide](./docs-site/guides/installation.mdx) for the full list, the native development path (Go / React / SDK), and operational tunables. Note: `config.example.yaml` is not the live runtime contract.

After changing OpenAPI, sqlc queries, WebSocket schemas, or migrations that affect generated types, run `make generate`.

## Roadmap

Continua is in alpha. The authoritative status breakdown of what's shippable, what's preview, and what's coming next lives at [`docs-site/roadmap.mdx`](./docs-site/roadmap.mdx).

Shippable today: REST ingest, Postgres persistence, River background jobs, trace/session/timeline/compare read APIs, the embedded React debugger (incl. engine runs console), project management, and the Python SDK.

Preview: durable engine workflow execution: the `continua-engine` worker runtime runs Go-defined workflows end-to-end with crash-recovery (event-sourced history + replay, activities, timers, signals, child workflows), but authoring is Go-only and the `/v1/engine/*` REST contract is not frozen. To run your own workflows, build a Go worker that embeds `engine/pkg/runtime` ([guide](./docs-site/guides/run-your-own-workflows.mdx)); `continua-engine serve` runs only the built-in demo definitions.

Planned (no implementation in the tree yet): live WebSocket runtime, proxy capture, and platform trace-replay execution against new code or model versions.

Early stub (don't rely on yet): the TypeScript SDK (`sdks/typescript`) has real files but no batching, decorators, or ingest helpers.

## Documentation

The full documentation site lives under [`docs-site/`](./docs-site/) (Mintlify) and is organised into six tabs:

- **Guides**: quickstart, [instrument your app](./docs-site/guides/instrument-your-app.mdx), [installation](./docs-site/guides/installation.mdx), [self-hosting](./docs-site/guides/self-hosting.mdx), [managing projects](./docs-site/guides/managing-projects.mdx), [run your own workflows](./docs-site/guides/run-your-own-workflows.mdx), and failure-debugging workflows.
- **Concepts**: [architecture overview](./docs-site/concepts/overview.mdx), [data model](./docs-site/concepts/data-model.mdx), [traces / spans / sessions](./docs-site/concepts/traces-spans-sessions.mdx), [events](./docs-site/concepts/events.mdx), [ingest lifecycle](./docs-site/concepts/ingest-lifecycle.mdx), [cost & tokens](./docs-site/concepts/cost-and-tokens.mdx), [projects & auth](./docs-site/concepts/projects-and-auth.mdx), [engine foundation](./docs-site/concepts/engine-foundation.mdx).
- **Debugger**: [tour of the UI](./docs-site/debugger/overview.mdx) plus per-page references for traces, trace detail, sessions, session compare, engine runs, command palette, and settings.
- **Python SDK**: [overview](./docs-site/sdk/python/overview.mdx), tracing, sessions, span events, batching & ingest modes, exceptions.
- **API Reference**: [auth & headers](./docs-site/api-reference/auth-and-headers.mdx) intro plus the auto-rendered OpenAPI playground.
- **Roadmap**: [shippable, preview, stubbed, and planned status](./docs-site/roadmap.mdx).

Related: [`engine/README.md`](./engine/README.md) for the engine binary's CLI commands, and [`sdks/python/README.md`](./sdks/python/README.md) for SDK-local development.

## Contributing

See [`CONTRIBUTING.md`](./CONTRIBUTING.md). The short version:

```bash
make generate
make lint
make test
```

Documentation in [`docs-site/`](./docs-site/) is authoritative for the public docs surface alongside the source tree.

## License

Continua is released under the [MIT License](./LICENSE).

---

<sub>Made with Go · Chi · Fx · Postgres · River · sqlc · React · Vite · TanStack Query · OpenAPI.</sub>
