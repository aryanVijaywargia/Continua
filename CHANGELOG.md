# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- A completed write of an engine v2 run stores how to undo it, as `undo_spec`, from the `undo` of its policy rule. `{{args.x}}` and `{{result.x}}` in the arguments of the undo are filled when the step completes, and a later policy does not change them. A value that is missing gives a `manual` undo with a reason, and never fails the call. The `undo` rule takes `idempotent`, which is false by default. Nothing runs an undo yet (#601)
- `continua engine policy apply|show|test`, `GET|PUT /v1/policy` and `POST /v1/policy:test` store and evaluate a versioned policy for tool calls: rules for each server and tool, with conditions on the arguments. The verdicts `deny` and `require_approval` are stored and are **not enforced yet**, and each one gives a warning. `idempotent` and, for SDK tools, `ignore_args` work (#594)
- The page **Policy** of the console (`/engine/policy`) edits the policy for tool calls. It shows the warnings and problems with their rule and line, keeps unsaved text, and tests a call against the stored policy. `400 invalid_policy` of `PUT /v1/policy` lists the problems in `detail.problems` (#600)
- AI preview: more model providers with an API key: Google Gemini, Mistral, xAI, DeepSeek, Groq, Together AI, Fireworks AI, Cerebras, Moonshot, Vercel AI Gateway, Hugging Face, Azure OpenAI and Amazon Bedrock, and custom OpenAI-compatible and Anthropic-compatible endpoints. The reasoning of a model goes back to that model in a tool loop when its API asks for it, and never to another one (#760)
- AI preview: **Settings** has a **Model providers** list to add, replace and remove the API key of each provider, also of one that is not selected. The forms for the AI model and semantic search offer the providers with a key first, and no longer have a key field of their own. `GET /api/ai/providers` lists the providers and the state of their keys, `PUT /api/ai/providers/{provider}/key` sets or deletes a key, and `POST /api/ai/providers/check` compares the list with the OS keychain (#761)
- AI preview: sign in with a ChatGPT plan in place of an API key: **Settings** > **Model providers** > **Continue with ChatGPT**, then the provider **ChatGPT plan** (`chatgpt`). The tokens stay in `$CONTINUA_HOME/chatgpt.json`, encrypted with a key in the OS keychain, and go only to OpenAI. OpenRouter can make a key for Continua with a sign-in too. The hosted part of `make ai-gate` runs on the plan, and its Ollama part runs only when `AI_GATE_OLLAMA_MODEL` is set (#762)
- `continua mcp wrap` records the tool calls of an agent to a stdio or Streamable HTTP MCP server, sends no call twice after a crash, and leaves no MCP server behind when a signal ends it (#150)
- Setup guides for Claude Code, Cursor, Hermes and OpenClaw, and a coverage table of what the MCP gateway records and does not record, with the probe results on Claude Code and Hermes. The Hermes guide is verified end to end with Hermes 0.20.1; the OpenClaw and Cursor guides are not yet verified (#587)
- `continua run -- COMMAND` records an agent as one run: the calls of each `continua mcp wrap` that the agent starts join it, also when the agent does not pass `CONTINUA_RUN_ID` on. A `continua mcp wrap` outside of it starts a new run after 10 minutes without a call. When an MCP session ends before the answer of Continua to a call, `POST /v1/calls:withdraw` gives the recorded result back, so the next equal call of the agent gets it and the write does not run twice (#584)
- AI preview: the session page has a copilot panel, as the trace page has. A chat in the panel can be deleted, and a cited trace or step opens its page, whose Back link returns to the chat. The setting **Trace AI runs**, off by default, makes each AI run a trace in the project `continua-ai`, with the times, tokens and sizes of its model turns and tool calls but no question, answer or recorded data (#624)
- AI preview: the release gate has an answer-quality eval of 31 questions over the `continua demo` traces, a resource check with the AI service on (`make measure-ai`), and `make ai-gate`, which runs both on a hosted model, a local Ollama model and Claude Code over MCP. CI runs the eval with the scripted model. New tests cover each tool's project boundary, unknown filter fields and ops, an injection corpus and the Host/Origin checks of each AI route (#625)
- `in_payloads` on `POST /api/spans/search` and the tool `search_spans` matches the words of the query in the input and output of the spans. It needs the SQLite store; Postgres answers 501 `payload_search_unsupported`. The first such search of a project starts a keyword index of its payload text, which each search brings up to date for up to 2 seconds; `index_coverage` tells how much it has read. With redaction on, the index holds redacted text. An MCP server with `--no-payloads` does not take the argument (#624)
- The server serves MCP over Streamable HTTP at `/mcp/{server}` and `/mcp/r/{run_key}/{server}`, for MCP 2025-11-25 and 2026-07-28, in front of the HTTP MCP servers that `continua mcp add|list|remove` keeps in `mcp-servers.json`. Each tool call is journaled as with `continua mcp wrap`. A 2026-07-28 agent that starts again within 10 minutes stays in the same pass, so a call that it already got the answer of runs again (#585)
- The debugger compares an engine v2 run and its fork side by side, aligned by step key, and marks the first divergence. Replayed steps show the cost that their spans recorded, $0. `GET /v1/runs` and the tool `list_runs` take `source_run_id`, which lists the forks of a run (#273)
- The owner of the engine v2 journal deletes each stored payload that no run, step or gate uses any more: when the engine starts, and then every 24 hours. Each transaction checks at most 100 payloads, with an index on each reference column. An AI thread that is about an engine v2 run, or that read it, is deleted with the run, also when its trace stays (#684)

### Changed
- AI preview: the semantic index reads the newest spans and traces first. A span that runs waits until it ends, or until it got no write for 10 minutes, so its text goes to the embedding model once and not after each change; `index_coverage` stays under 1 meanwhile. Clients that send the same new query at the same time share one request to the model (#720)
- `continua mcp wrap --header` and `continua mcp add --header` expand only `${NAME}`. A bare `$NAME` is now literal text: write `${NAME}` for an environment variable (#585)

### Fixed
- Session compare matches the steps after a step that only one trace has. Before, it showed each of them as removed and added (#788)
- AI preview: a semantic query near the daily token cap no longer fails with "the daily token cap is used up" while tokens are left. The check could count a request that ended at that moment twice (#786)
- A tool call of an engine v2 run whose arguments or result nest deeper than about 1000 levels no longer fails with "malformed JSON" each time that its caller sends it. The journal stores a value that nests over 500 levels deep by its SHA-256 (#601)
- The dialogs of the web UI keep the keyboard focus inside while they are open, close on Escape, and give the focus back to the control that opened them. The shortcuts of the command palette and the copilot do nothing behind an open dialog (#670)
- The MCP sessions of one agent process share one engine v2 run, also when the agent opens a session for each call and sends a trace on some calls only. Before, such an agent spread one life over several runs, and after a restart with the same trace a write could run again. A run that keeps a call with a new trace takes that trace in, so a restart finds the run by the trace also after 10 minutes (#735)
- An idle SQLite server no longer keeps about 12 MB more memory after a large read, such as the first catch-up and query of the semantic search: each read connection's page cache is 500 KiB instead of SQLite's 2 MB (#737)
- Python SDK: a trace keeps the input that `set_input()` sets inside the `with TraceContext(...)` block. Before, only an input set before the block was sent. A string with a lone surrogate no longer drops its record: the surrogate becomes U+FFFD (#767)
- AI preview: the redactor finds cookies, objects below a secret key, JSON that is cut short, more token formats and Authorization schemes, and keeps code, ids and the counts of a model's tokens. A key that the AI settings could not remove from the credentials file no longer hides a newer key in the keychain, and `localhoſt` is no longer a loopback host (#670)
- With redaction on, the cursor of `get_trace_events` holds no span id of the producer, and a trace search tests all the span filters on one span (#712)
- AI preview: a chat that was open when the server answered "not found" now always starts a new chat. Before, the chat could stay on a deleted thread when its actions were applied out of order (#624)
- The trace digest of an engine v2 run does not count a call abandoned before it went upstream as a failed span, an error event or a root cause; `totals.abandoned_call_count` counts such calls. The digest knows them by their status message until #710 marks them (#710)
- An agent that cancels a call whose recorded result comes after the cancel, and keeps that MCP session open, no longer runs the write again in another open session. `continua mcp wrap` gives the result back at once, and not at the end of the session, and the next equal call of the same session waits until Continua has it back (#742)
- On Linux, `continua run` could stop again when its stopped job went on, and then stay stopped: a change of the command from before the SIGCONT stopped it before it passed the SIGCONT on. It now ignores such a change until it has passed the SIGCONT on (#744)
- On SQLite, a project delete no longer stops ingest until it ends, which took 26 s for a project of 950,000 spans. It deletes the data in batches of at most 500 spans, each in its own transaction. Only the last transaction still reads every span that is left in the file: 0.2 s for 50,000, 4 s for 950,000. A delete that ends early leaves the project with the rest of its data, and the same request again deletes it. The answer also comes when the delete takes longer than 60 s (#700)

## [0.2.0] - 2026-12-18

### Changed
- **Breaking:** `GET /api/traces/{id}/spans` no longer returns span `input`, `output`, or `metadata`; each span carries `has_input`/`has_output`, and `GET /api/traces/{id}/spans/{span_uuid}/payload` returns one span's payloads (#317)
- Redesign operator console with M3 editorial design language: top-nav layout replacing sidebar, Inter 900 bold headlines, landing page replica of ux_design.html, full M3 color token system, and Material Symbols icons

### Added
- `GET /v1/runs/{id}/digest` returns a compact outline of an engine v2 run: its failure, calls in doubt, gates, replay, undo state and totals. It is also the tool `get_run_digest`, and `GET /v1/runs` is the tool `list_runs`. An AI thread or run can be about an engine run, and is deleted with the trace of the run (#617)
- Semantic search in the AI preview (`CONTINUA_AI_PREVIEW=1`), off until you turn it on in Settings: `mode` `semantic` or `hybrid` on `POST /api/traces/search` and `POST /api/spans/search`, and so on the tools `search_traces` and `search_spans`, finds traces and spans by meaning with an embedding model of OpenAI, OpenRouter, Ollama or another OpenAI-compatible server. It needs the SQLite store (#618)
- AI preview: runs in the small context window of a local model make tool calls, with a shorter prompt and fewer tools. The connection test also measures the fast model, and reads the context window from Ollama, LM Studio and the llama.cpp server. An AI thread is deleted with each trace or session that it read (#702)
- The Engine runs page lists engine v2 runs with their steps, and the trace page loads the full payload of a step from the journal (#586)
- `POST /api/analytics/query` counts and measures traces or spans in groups: cost, tokens, duration percentiles and error rate by status, name, kind, model, provider, day or hour, over a required time range. It is also the tool `aggregate` (#616)
- AI threads and runs in the AI preview (`CONTINUA_AI_PREVIEW=1`): `/api/ai/threads` and `/api/ai/runs` answer questions about the recorded data with read-only tools, stream their events with a `seq` to resume from, check each citation, and stop at limits for turns, tool calls, tokens and time and at a daily token cap (#621)
- `GET /api/traces/{id}/digest` returns a compact outline of a trace, `GET /api/traces/{id}/find` searches one trace with a regular expression, and the span payload endpoint takes `offset`, `max_chars`, `json_path` and `grep` to read a window of the payload text (#615)
- Release archives for macOS, Linux and Windows on amd64 and arm64, built by GoReleaser with the web UI embedded, and a `FROM scratch` Docker image that runs as user 65532 (#463)
- Install a release with Homebrew (this repository is the tap, `Casks/continua.rb`) or with `install.sh`, which checks the SHA-256 checksum and installs `continua` to `~/.local/bin` without sudo (#464)
- Python wheels for macOS, Linux and Windows on amd64 and arm64 that contain the Python SDK and the `continua` binary, built from the release archives. Each release uploads them to PyPI as `continua-sdk` (#465)
- Add batch ingestion pipeline with idempotency, payload truncation, and trace/span/event processing
- Initial project scaffold
- OpenAPI contract-first API design
- PostgreSQL and SQLite database support
- React web UI with Vite
- Python and TypeScript SDKs
- Docker and Kubernetes deployment configurations
