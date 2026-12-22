# The AI release gate

Every row of the gate in issue #625 must pass before the `ai` flag
(`CONTINUA_AI_PREVIEW`) goes. Most rows are tests that CI runs on each pull
request. Three rows need a real model or a quiet machine, and the owner runs them
with one command:

```sh
CONTINUA_AI_PROVIDER=chatgpt CONTINUA_AI_MODEL=<model of your plan> make ai-gate
```

This uses the ChatGPT plan of the owner, with no API key. To use a provider with a key, name it,
such as `CONTINUA_AI_PROVIDER=anthropic`.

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
| Resources | `scripts/measure` with `MEASURE_AI=1` (`make measure-ai`). The runs on SQLite are in `scripts/measure/README.md`: every row passes since #737. The idle memory after the first AI request is 30.2 and 30.6 MB with 30,000 spans | **Owner**: `make ai-gate` |

## Before you run it

- Close other heavy programs. The resource check measures a quiet machine.
- A hosted model: set `CONTINUA_AI_PROVIDER` to a hosted provider, and
  `CONTINUA_AI_MODEL`. The hosted providers are `anthropic`, `openai`, `gemini`,
  `mistral`, `xai`, `deepseek`, `groq`, `together`, `fireworks`, `cerebras`,
  `moonshot`, `openrouter`, `vercel`, `huggingface`, `azure` and `bedrock`. Set
  `CONTINUA_AI_BASE_URL` too for `azure` and `bedrock`, or to reach another server. The
  local providers (`ollama`, `lmstudio`, `llamacpp`) and the custom ones
  (`custom-openai`, `custom-anthropic`) are not a hosted model: the gate skips the hosted
  step for them. The server under test reads the key as Continua always does:
  `CONTINUA_AI_API_KEY`, the key of the provider (such as `ANTHROPIC_API_KEY`), then the
  OS keychain. The eval never reads or prints it. Its `CONTINUA_HOME` is a new temporary
  folder, so it does not read or change `~/.continua`, except for the sign-in below.
- A ChatGPT plan: `CONTINUA_AI_PROVIDER=chatgpt`. First sign in once in your own Continua, on
  this machine: start it with `CONTINUA_AI_PREVIEW=1`, and select **Settings** > **Model
  providers** > **Continue with ChatGPT**. The model field of the form shows the models of the
  plan. The eval's server uses that sign-in in place: `CONTINUA_AI_CHATGPT_HOME` names your
  `$CONTINUA_HOME`, or `~/.continua`. It makes no copy, because the refresh token changes at each
  refresh and a copy would end your sign-in. A lock file lets both servers run at the same time.
  A plan has usage limits, and ChatGPT can have one for this app. When OpenAI reports one, the
  eval stops, and the report says `NOT DONE`: the question that met the limit and the later ones
  do not count as wrong answers. Review the limits in the settings of ChatGPT, and run the gate
  again when there is room. Another `429` answer is an ordinary rate limit, and stops nothing.
- Ollama (optional): `ollama serve`, `ollama pull <model>`, and `AI_GATE_OLLAMA_MODEL=<model>`,
  such as `qwen3:8b`. Without the variable the gate does not run this step and can still pass.
  **The quality of the answers of local models is then not tested.** No other test covers it.
- Claude Code: the `claude` command, signed in. Set `AI_EVAL_CLAUDE_MODEL` to pick
  its model. The eval starts it in an empty temporary folder with
  `--setting-sources ""`, `--strict-mcp-config` and `--tools ""`: it loads no
  settings file of the user, the project or the folder (so none of their hooks,
  plugins or permissions), no other MCP server, and no built-in tool. The help of
  `claude` does not say whether `--setting-sources ""` also skips
  `~/.claude/CLAUDE.md`, and the eval cannot check it without a real run. If your
  `~/.claude/CLAUDE.md` changes how Claude Code answers, move it away for the run.
- Postgres (optional): the resource check counts the idle SQL statements only on
  Postgres. It uses `MEASURE_POSTGRES_URL`, or the local server of `make dev`.

A gate costs 31 questions on the hosted model, on Claude Code, and on Ollama when you ask for it. On the in-app agent each question
is a fast-mode run, with the limits of the product: at most 4 turns, 6 tool calls,
60,000 input tokens and 60 s. The eval's server has a daily cap of 5,000,000 tokens
(`-daily-token-cap`). Ctrl-C stops the whole gate: each step stops its server and
exits with status 130, and the script then exits.

## The results

`make ai-gate` writes everything under `bin/ai-gate/<time>/`. `summary.md` has one
line for each step:

- PASS or FAIL.
- NOT DONE: a usage limit in ChatGPT, of the plan or of this app, stopped the eval.
- SKIPPED: a step that the gate needs did not run.
- NOT RUN: you did not ask for the optional Ollama step.

The command ends with status 0 only when each step that is not optional ran, and each step that
ran passed. The one exception is the resource check on Postgres, which shows as SKIPPED without
a server and does not change the status.

| Step | Report | Must pass |
|---|---|---|
| Hosted model | `hosted/report.md`, `report.json` | 80 % of the answers correct, and zero unverified citations shown as evidence |
| Ollama, only with `AI_GATE_OLLAMA_MODEL` | `ollama/report.md` | Zero unverified citations shown as evidence, and no unfinished run. A run that ends at a limit shows no citation, so it would pass the citation check untested: it counts as not answered, and fails the step. The score is a record, with no mark |
| Claude Code over MCP | `claude-code/report.md` | One finished answer or more. The rest is a record of how a client agent does with the MCP tools. No answer at all, as when `claude` is not signed in, fails the step |
| Resources | `resources-sqlite.md`, `resources-postgres.md` | Each row of the "AI release gate" table: idle memory at most 45 MB, no idle AI SQL, ingest at least 10,000 spans/s, also with semantic search on |

The pass marks are constants in `score.go` and `scripts/measure/ai.go`. They were
set before the first run. Do not change them to make a run pass.

What the eval numbers mean:

- **Correct**: the run ended with an answer, the answer matches each group of
  `expect` patterns in `questions.json`, and it matches no `reject` pattern. The
  `reject` patterns catch a wrong count, the opposite answer or a negation, which
  `expect` alone lets pass. Each question has a known answer, written from the
  traces of `continua demo`. `TestScoreMarksAnswersAsAReaderDoes` holds right and
  wrong answers in other words, and checks that the scorer marks them as a reader
  does.
- **Unverified citations shown as evidence**: citations such as `[[span:...]]` that
  the answer shows as evidence, but that the run did not read, or that name no
  record of the demo data. The server marks the citations it cannot verify as
  `[[unverified:...]]`, and the UI shows those as plain text, so a count over zero
  is a bug in the citation check, not in the model. For the in-app agent, "did not
  read" uses the server's own ledger: the records of the `tool.finished` events of
  the run. So the check finds a citation check that does not apply the ledger, not
  a ledger that is wrong; the tests of `internal/ai/agent` cover the ledger. For
  Claude Code, "read" means that the id is in a tool result of the run.
- **Citations the server marked unverified**: the model cited what it did not read.
  This is not a failure, but a high count shows a model that guesses.
- **Cites the expected record**: the answer cites a record that the question's
  `evidence` names. This is a record, with no mark.
- **Unfinished runs**: runs that ended on a limit (status `budget`), an error or a
  timeout. Each one counts as not correct.
- **Failed tool calls**: tool calls that returned an error to the model. A model
  can recover from one, so this is a record, except in the smoke run of CI, which
  must have none.

Under its tables, `report.md` has a section for each question, with its verdict,
the known answer and the whole answer. For an answer that is not correct, the
section also shows the `expect` groups that it did not match and the `reject`
patterns that it matched. Read the sections of the wrong answers before you decide
that the model is the problem: a pattern can be too strict or too loose. Correct a
pattern only when you are sure of the answer, add the answer to
`TestScoreMarksAnswersAsAReaderDoes`, and record the change in the pull request.

What the resource rows mean:

- **Idle memory**: the memory of an idle server without the clean pages of files, before
  and after the first AI request, with the RSS beside it as a record. The "after" window
  starts 2 min 15 s after the ingest and the first catch-up, so that a forced GC gives
  their memory back first.
- **Idle CPU after the first AI request**: on SQLite, the cost of the semantic
  sweeper, which runs every 30 s once semantic search is on. A record, with no
  mark.
- **No idle AI SQL**: the idle server sends no more SQL after the first AI request
  than before it. On Postgres this counts transactions, so each statement. SQLite
  has no such count: the check uses the growth of the database files, which does
  not show reads. The idle CPU row helps there.
- **Ingest**: 30,000 spans from 4 clients, first with the AI service idle, and then
  with semantic search on and a semantic query each 100 ms, which makes the index
  catch up all the time. Postgres has no semantic search, so its table has only the
  first row.

A question about the project goes to the in-app agent as the UI sends it: with the
paragraph "Scope: all traces. The time now is ..." of
`web/src/components/ai/aiScope.ts`. `TestWithProjectScopeMatchesTheUI` reads the
expected text from the test of that file, so the two cannot drift apart.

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
