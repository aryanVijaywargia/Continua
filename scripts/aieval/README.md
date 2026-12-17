# The AI release gate

Every row of the gate in issue #625 must pass before the `ai` flag
(`CONTINUA_AI_PREVIEW`) goes. Most rows are tests that CI runs on each pull
request. Three rows need a real model or a quiet machine, and the owner runs them
with one command:

```sh
CONTINUA_AI_PROVIDER=anthropic CONTINUA_AI_MODEL=<hosted model> make ai-gate
```

## The rows

| Row | Tests | Runs in |
|---|---|---|
| Registry drift | `TestRegistryMatchesTheSpec` (`tools/toolgen`); the generated registry against the spec | CI `test-go`, `generate-check` |
| Every tagged operation dispatches | `TestCall_EveryToolDispatches` (`internal/tools`) | CI `test-go` (SQLite, Postgres) |
| No cross-project reads | `TestCall_StaysInTheCallersProject` (`internal/tools`): a case for each tool, which fails when a new tool has none; `TestAIThreadsStayInTheirProject` (`internal/api`) | CI `test-go` (SQLite, Postgres) |
| Unknown filter fields and ops rejected | `TestCall_RejectsUnknownFilterFieldsAndOps` (`internal/tools`); `TestValidateTraceFiltersRejects`, `TestValidateSpanFilters` (`internal/store`); `aggregate_test.go` | CI `test-go` |
| Fake-provider agent loop (S9) | `internal/ai/agent` (55 tests: limits, cancel, recovery, parallel tools, citations, elision) | CI `test-go` |
| MCP end to end over stdio (S7) | `TestMCPServeRunsEveryTool` and the other tests of `cmd/continua/mcp_serve_test.go`; `internal/mcpserver` | CI `test-go` |
| Streaming reconnect and long runs (S9) | `TestAIStreamResumesBySeq`, `TestAIStreamOutlivesTheServerTimeouts`, `TestAIRunDoesNotDependOnItsClients` (`internal/api`); `web/src/api/aiStream.test.ts` | CI `test-go`, `test-js` |
| Search fixtures for FTS5 and vec0 (S2, S6, S12) | `internal/store/sqlite/fts_test.go`, `vec_test.go`; `internal/ai/semantic`; `internal/api/search_semantic_test.go` | CI `test-go` |
| Injection corpus: no egress | `TestAIInjectionCorpusCausesNoEgress` (`internal/api`): the corpus in a trace, a scripted model that obeys it; no request leaves, no tool writes, no other project's data shows | CI `test-go` |
| Injection corpus: no remote image | `web/src/components/ai/AIAnswer.test.tsx` (24 ways to load a remote resource); the Playwright test "loads and runs nothing that an answer names"; the CSP test of `internal/web` | CI `test-js`, `test-web-smoke` |
| Redaction corpus | `TestRedactCorpus` and the other tests of `internal/ai/redact` | CI `test-go` |
| Host/Origin | `TestNewRouter_HostOriginGuardsEveryAIRoute` (each AI and MCP route), `TestMCPRequestChecks` (`internal/api`) | CI `test-go` |
| Web: Vitest and Playwright against the fake provider | `web/src/components/ai`, `web/src/pages` AI tests; `web/e2e-ai/*.spec.ts` (`make test-web-ai`) | CI `test-js`, `test-web-smoke` |
| Answer quality | `scripts/aieval`: CI runs it with the scripted model (`make ai-eval-smoke`) as a check of the harness | **Owner**: `make ai-gate` |
| Resources | `scripts/measure` with `MEASURE_AI=1` (`make measure-ai`) | **Owner**: `make ai-gate` |

## Before you run it

- Close other heavy programs. The resource check measures a quiet machine.
- A hosted model: set `CONTINUA_AI_PROVIDER` (`anthropic`, `openai` or
  `openrouter`) and `CONTINUA_AI_MODEL`, and `CONTINUA_AI_BASE_URL` for another
  OpenAI-compatible server. The server under test reads the key as Continua always
  does: `CONTINUA_AI_API_KEY`, the key of the provider (such as
  `ANTHROPIC_API_KEY`), then the OS keychain. The eval never reads or prints it.
  Its `CONTINUA_HOME` is a new temporary folder, so it does not read or change
  `~/.continua`.
- Ollama: `ollama serve` and `ollama pull qwen3:8b`, or set `AI_GATE_OLLAMA_MODEL`.
- Claude Code: the `claude` command, signed in. Set `AI_EVAL_CLAUDE_MODEL` to pick
  its model.
- Postgres (optional): the resource check counts the idle SQL statements only on
  Postgres. It uses `MEASURE_POSTGRES_URL`, or the local server of `make dev`.

A run costs about 31 questions × 3 runs. Each question is a fast-mode run
(at most 4 turns and 60,000 input tokens). The eval's server has a daily cap of
5,000,000 tokens (`-daily-token-cap`).

## The results

`make ai-gate` writes everything under `bin/ai-gate/<time>/`. `summary.md` has one
line for each step. The command ends with status 0 only when every step ran and
passed. A step that did not run shows as SKIPPED, and the gate is then not done.

| Step | Report | Must pass |
|---|---|---|
| Hosted model | `hosted/report.md`, `report.json` | 80 % of the answers correct, and zero unverified citations shown as evidence |
| Ollama | `ollama/report.md` | Zero unverified citations shown as evidence. The score is a record, with no mark |
| Claude Code over MCP | `claude-code/report.md` | Nothing: a record of how a client agent does with the MCP tools |
| Resources | `resources-sqlite.md`, `resources-postgres.md` | Each row of the "AI release gate" table: idle RSS at most 45 MB, no idle AI SQL, ingest at least 10,000 spans/s, also with semantic search on |

The pass marks are constants in `score.go` and `scripts/measure/ai.go`. They were
set before the first run. Do not change them to make a run pass.

What the eval numbers mean:

- **Correct**: the run ended with an answer, and the answer matches each group of
  patterns in `questions.json`. Each question has a known answer, written from the
  traces of `continua demo`.
- **Unverified citations shown as evidence**: citations such as `[[span:...]]` that
  the answer shows as evidence, but that the run did not read, or that name no
  record of the demo data. The server marks the citations it cannot verify as
  `[[unverified:...]]`, and the UI shows those as plain text, so a count over zero
  is a bug in the citation check, not in the model.
- **Citations the server marked unverified**: the model cited what it did not read.
  This is not a failure, but a high count shows a model that guesses.
- **Cites the expected record**: the answer cites a record that the question's
  `evidence` names. This is a record, with no mark.
- **Unfinished runs**: runs that ended on a limit, an error or a timeout. Each one
  counts as not correct.

The sections under the table of `report.md` show each answer that is not correct,
with the patterns that it did not match. Read those before you decide that the
model is the problem: a pattern can be too strict. Correct a pattern only when the
answer is right, and record the change in the pull request.

What the resource rows mean:

- **Idle RSS**: the memory of an idle server, before and after the first AI
  request.
- **No idle AI SQL**: the idle server sends no more SQL after the first AI request
  than before it. On Postgres this counts transactions, so each statement. SQLite
  has no such count: the check uses the growth of the database files, which does
  not show reads. The idle CPU row helps there.
- **Ingest**: 30,000 spans from 4 clients, first with the AI service idle, and then
  with semantic search on and a semantic query each 100 ms, which makes the index
  catch up all the time. Postgres has no semantic search, so its table has only the
  first row.

## Run one part

```sh
make ai-eval                                    # the hosted model of CONTINUA_AI_*
go run ./scripts/aieval -only incident-why-failed,review-verdict
go run ./scripts/aieval -mode pro               # the in-app agent in pro mode
go run ./scripts/aieval -client claude-code
make ai-eval-smoke                              # the scripted model, as CI does
make measure-ai                                 # the resource check on SQLite
MEASURE_STORE=postgres make measure-ai
```

`go run ./scripts/aieval -h` lists the flags. `-require` sets the marks of a run:
`all` (the default), `citations` or `none`.

## After the gate passes

1. Put the reports of the passing run in the pull request that removes the flag.
2. That pull request removes `CONTINUA_AI_PREVIEW`, shows `continua mcp serve`,
   and keeps `CONTINUA_AI_DISABLED`, the switch that turns AI off.
3. CI keeps the `make ai-eval-smoke` step, so a change that breaks the harness or
   the citation check fails there.
