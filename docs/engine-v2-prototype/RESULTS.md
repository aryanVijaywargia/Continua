# Engine v2 prototype gate (Epic 0, #579): results

Branch `claude/project-thread-5icesz`, run on 2026-12-15 on one macOS laptop (Darwin 27, Apple SSD). This branch is throwaway. It does not merge.

What was built for the test:

- Journal tables `engine_runs`, `engine_steps`, `engine_gates` and `engine_policy`, created on first use in the platform SQLite file. Package `internal/journal`.
- Hand-written handlers in `continua serve`: `/v1/runs`, `calls:begin`, `calls/{seq}:complete`, `calls/{seq}:abandon`, `/v1/runs/{id}/undo`, `/v1/gates/{id}/wait`, `/v1/gates/{id}/decision`, `/v1/executors/poll`, `/v1/executors/{id}/attach` and `PUT /v1/policy`. A step and its span commit in one transaction. The spans show in `/api/traces`.
- The stdio shim `continua mcp wrap --name S -- <cmd>` and `continua run [--replay R] -- <cmd>`. Package `internal/mcpgw`.
- A toy MCP server, `internal/mcpgw/e2e/toymcp`. `append_line` is the external counter. `delete_line` is the compensator and dedupes by `_meta["continua/idempotency_key"]`.
- Tests in `internal/mcpgw/e2e` with real processes and `kill -9`.

How to run them:

```
CONTINUA_ENGINE_E2E=1 go test ./internal/mcpgw/e2e/ -run 'TestP[1-7]' -v                        # Python client and raw JSON-RPC
CONTINUA_ENGINE_E2E=1 CONTINUA_E2E_CLAUDE=1 go test ./internal/mcpgw/e2e/ -run 'Claude' -v    # claude -p, haiku, a few cents
CONTINUA_ENGINE_E2E=1 CONTINUA_E2E_P8=1 go test ./internal/mcpgw/e2e/ -run TestP8 -v -timeout 20m
```

## Results

Clients: Claude Code 2.1.347 (`claude -p --model haiku`, headless) and the Python MCP SDK 1.26.0. Hermes and OpenClaw are not installed on this machine, so they did not run.

| Test | Claude Code | Python client | Numbers |
| --- | --- | --- | --- |
| P1 capture, `tools/list` byte-identical | pass | pass | With the raw driver, responses to `initialize`, `tools/list` and `ping` are byte-identical with and without the shim for 2025-06-18, 2025-11-25 and 2026-07-28 (710-byte `tools/list`). Claude: 2 calls, 2 steps, 2 spans. Python: 3 calls, 3 steps, 3 spans. A 2026-07-28 `tools/call` with no `initialize` is journaled. |
| P2 kill -9 server during a hold | pass | pass | Server down 3 s during the hold. Python: the original call returned after 3.1 s with no error. Claude: held 3.1 s, the original call returned the result. Counter 1 line. |
| P3 kill -9 agent and shim during a hold | pass | pass | The retried call (a new run) adopted the approved gate. The first step is `superseded`. Upstream appends 1, file has 1 line. Python: 5 of 5 runs with agent and shim killed, and 5 of 5 with only the agent killed. |
| P4 replay with `--replay R` | pass | pass | Same task: 3 of 3 steps `replayed`, 0 upstream calls, counter 2 before and after. Changed line: a divergence gate with candidate seq 3, rejected, counter unchanged. Fails open when the run id does not reach the shim, see finding 4. |
| P5 crash boundaries | pass | pass (raw JSON-RPC) | See the crash table below. Upstream appends 1 in every case. |
| P6 undo through a live shim | not run | pass (raw JSON-RPC) | Completion order b, a, c. Plan seq 3, 1, 2. Shim A killed after the first compensation. Shim B finished. Ledger: `c applied`, `c deduped`, `a applied`, `b applied`. A second click ran nothing. |
| P7 client matrix | see below | see below | |
| P8 load | n/a | n/a | No `SQLITE_BUSY` in any run. Added p99 under 20 ms only for steady load with normal sync and group commit. Bursts of 100 at once and `F_FULLFSYNC` fail. See the P8 table. |

Exit rule:

- P1 to P5 pass for Claude Code. The rule also needs Hermes or OpenClaw, and neither is installed here, so that half is open. The Python MCP client passes P1 to P5 as well.
- No client cut a hold before 30 s, so error-and-retry does not become the main approval path.
- An unmodified agent (Claude Code) was captured, so the Python SDK (#582) does not have to come before #580.

P5 crash table. Each row kills a process at one point, then resumes the same run with the same call.

| Kill point | Step after the crash | Counter after the crash | Resume | Final counter |
| --- | --- | --- | --- | --- |
| shim, before `calls:begin` | none | 0 | executes once | 1 |
| shim, after the upstream call | `in_doubt` | 1 | `in_doubt` gate, decided `supply_result`, nothing re-ran | 1 |
| shim, after the result commit | `completed` | 1 | returns the recorded result | 1 |
| server, after the begin commit, before the answer | `running` | 0 | the shim retries begin with the same `client_call_id` and executes once | 1 |
| server, during a 3 s upstream call | `running` | 0, then 1 when the call ends | the live shim re-attaches and completes, no `in_doubt` | 1 |

Claude Code ran the first three rows. The two server rows ran with the raw driver.

## P7 client matrix

| | Claude Code 2.1.347 | Python MCP SDK 1.26.0 | Hermes | OpenClaw |
| --- | --- | --- | --- | --- |
| Hold limit, no progress | no cut in 200 s (the shim's cap); the model then got the rung-3 text | no limit by default; held 90 s (the shim's cap) | not run | not run |
| Hold limit, progress every 5 s | no cut in 200 s (the shim's cap) | no limit by default; held 90 s, 17 progress | not run | not run |
| With `read_timeout_seconds=10` | n/a | `McpError` "Timed out" at 10.0 s, no `notifications/cancelled` | not run | not run |
| Sends a progress token | yes, on every `tools/call` | only with `progress_callback` | not run | not run |
| `_meta` keys on `tools/call` | `claudecode/toolUseId`, `progressToken` | none, or `progressToken` | not run | not run |
| `_meta.traceparent` | no | no | not run | not run |
| Agent environment reaches the shim | yes, all 74 variables | no: 5 variables, `CONTINUA_RUN_ID` dropped | not run | not run |
| A shim crash reaches the model as | tool error "Connection closed" | not measured | not run | not run |

Hermes and OpenClaw: `which hermes openclaw` finds neither, so the exit rule's "one of Hermes or OpenClaw" is not met on this machine.

## P8 load

100 agents, each call is `calls:begin` plus `calls:complete`, two write transactions. Ingest posts 50-span batches of about 1 KB per span to `/v1/ingest` at 5,000 spans/s. "Burst" sends 100 calls at the same moment, 20 times. "Steady" runs 100 agents at about one call per second each for 10 s. Latency is the whole call, in ms. "Added" is the change from the same mode with no ingest.

The laptop was not idle. Other sessions (a headless browser, git, Spotlight) kept the load average at 7 to 9 for every run, and the outliers below come from that. Each configuration ran 3 or 4 times. Medians, then each run's "added p99".

| Sync | Journal commits | Mode | Call p50 / p99 during ingest | Added p99, each run | Ingest reached | Verdict |
| --- | --- | --- | --- | --- | --- | --- |
| normal (WAL, `synchronous=FULL`) | one per write | steady | 3.5 / 420 ms | 2, 17, 550, 1393 ms | 4,293 to 4,998 spans/s | fail: 2 of 4 runs under 20 ms |
| normal | one per write | burst | 79 / 289 ms | 260, -424, 40, 171 ms | 4,988 or more | fail |
| normal | group commit | steady | 1.9 / 26 ms | 5, 5, -66 ms | 4,994 or more | **pass**: 3 of 3 |
| normal | group commit | burst | 63 / 92 ms | 228, 30, 20 ms | 4,996 or more | fail, close |
| `F_FULLFSYNC` per commit | one per write | steady | 382 / 1,507 ms | 2012, 1289, 1298, 1491 ms | 2,979 to 3,757 spans/s | fail, ingest falls behind |
| `F_FULLFSYNC` | one per write | burst | 673 / 1,351 ms | 452, 395, 541, 396 ms | 3,744 to 4,018 spans/s | fail |
| `F_FULLFSYNC` | group commit | steady | 49 / 332 ms | 438, 94, 290 ms | 4,996 or more | fail |
| `F_FULLFSYNC` | group commit | burst | 94 / 209 ms | -7, 127, 170 ms | 4,993 or more | fail |

The fsync cost: one call with no load takes 1.1 to 4.0 ms with normal sync and 9.6 to 17.6 ms with `F_FULLFSYNC`. That is about 4 to 6 ms for each of the call's two commits.

`SQLITE_BUSY`: 0 in all 14 configuration runs. Journal call errors: 0. Ingest errors: 0.

## Findings that change the design

Section numbers are those of `fable-design.md` (the v2 design).

1. **2.4, occurrence.** The design counts the occurrence on the server, from the run's earlier steps. That breaks every resume. A resumed agent sends call #1 again, the server counts #2, and the write runs a second time. Change: the caller counts occurrences per pass (one shim process, one SDK attempt) and sends the number in `calls:begin`. The prototype does this, and P5 needs it. Open point: two live shims of one server in one run both count from 1, so the second identical call matches the first's step. Epic 1 must refuse that match while the first step's executor is still attached.
2. **4.3, adoption.** "Adopt an open or decided gate with the same server, tool and args hash" lets two identical calls in one run share one single-use approval, and lets a second call take over a hold that is still alive. Change: a call adopts a gate only when the gate's holder is gone, that is, its executor detached or its step is superseded. P3 passes with this rule.
3. **3.4 and 6.2, executor liveness.** "Marks every running step whose executor is gone" needs a liveness signal, and the design names none. The prototype uses a held-open `GET /v1/executors/{id}/attach`. When it drops, the server marks that executor's running steps `in_doubt` at once. After a server start, the server waits 3 s before the sweep, so live shims can attach again. With this, a server kill made no false `in_doubt` step (P5, last row). Add the endpoint and the grace to 6.2.
4. **2.3, signal 2 (`CONTINUA_RUN_ID` in the environment).** The Python SDK's default `stdio_client` environment has 5 variables and drops `CONTINUA_RUN_ID`. Then `continua run --replay R` silently makes a new live run, and in P4 both writes went upstream again. This breaks the replay promise for the default Python setup. Claude Code passes all 74 variables. Change: a replay must not depend on the environment alone. Proposal: `continua run` registers its process id with the server, and a shim with no run id sends its parent process chain, so the server can bind it. While a replay run is armed and no shim has bound to it, a write call waits on a gate. It must not run live.
5. **4.2, gate lifecycle.** After a decision, the shim claims the approval with a second `calls:begin` (`approved` to `consumed`), then sends the call upstream. If the agent closes its stream between the claim and the send, the call never runs and the approval is gone. The design has no way back. Change: add `consumed` back to `approved` when the claimant abandons the call before it goes upstream. The prototype has `POST /v1/runs/{id}/calls/{seq}:abandon`. Also, a shim that sees the agent's EOF must record the results of calls already sent upstream before it exits. Both come from reading the claim path. The race did not happen in 10 P3 runs (5 of them kill only the agent, so the shim sees EOF), so it is not measured.
6. **5.3, undo "at least once".** The P6 retry was harmless only because the toy compensator dedupes on `_meta["continua/idempotency_key"]`. A real MCP server ignores unknown `_meta` keys, so the same crash runs `delete` twice. Change: retry a compensation automatically only when the undo rule says the compensator is idempotent. Otherwise a compensation that crashed after it went upstream becomes `in_doubt` and opens a gate, as a write step does.
7. **5.4, who runs a compensation.** Any live shim of server S runs compensations for any run. In P6, shim B started with no run and still ran the compensations of shim A's run. That matches the design, but shim B can have another working directory, environment and credentials. Change: store the original shim's argv and cwd on the run's steps, and let `executors/poll` prefer a shim that matches them.
8. **4.3, hold ladder.** Both clients kept a held call open for the whole cap: Claude Code for 200 s, with and without progress, and the Python SDK for 90 s. Neither cut a hold before 30 s, so by the exit rule rung 1 stays the main approval path, and a 50 s `hold_for` gives up long before these clients do. Change: make `hold_for` a per-client default, keyed on `clientInfo.name` when the client sends `initialize`, and keep 50 s for unknown clients. Claude Code's real limit is above 200 s and is not measured. Epic 3 must measure it before it picks the value. The Python SDK with a `read_timeout_seconds` raises "Timed out" and sends no `notifications/cancelled`, so the shim learns about it only at EOF. The gate stays pending, which is correct. Claude Code sends a progress token on every call, so progress costs nothing to support.
9. **6.1 and 6.3, one writer, two commits per call.** With one transaction per journal write, as the design has it, a steady 100 calls/s during the 5,000 spans/s ingest passed in only 2 of 4 runs, and in the worst run the call p99 was 1.4 s. Group commit fixed the steady case (call p99 25 to 45 ms, added p99 under 5 ms, 3 of 3 runs). Group commit means one write transaction for all the calls that queue while the previous commit runs, one savepoint per call. Change: make group commit part of the journal writer in Epic 1. Two limits stay. A burst of 100 calls at the same moment still adds 20 to 228 ms at p99, because the one writer spends about 0.2 to 0.3 ms on each journal write, span included, and 100 calls are 200 writes. And `F_FULLFSYNC` per commit costs 4 to 6 ms on this SSD. Without group commit it cut ingest to 2,979 to 3,757 spans/s, and with it the call p99 was still 120 to 460 ms. Do not offer full fsync per commit as an option. Keep WAL with `synchronous=FULL`, as the store has today.

## What did not run

- Hermes and OpenClaw: not installed.
- P6 with Claude Code: undo is user-triggered and runs in a shim, so the agent plays no part. The raw driver covers it.
- P5 server rows with Claude Code: the raw driver covers them. Claude Code ran the three shim rows.
