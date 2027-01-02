# Changelog

## 0.3.0

- Removed: `EngineControlClient`, `ActivityWorker`, `ActivityTaskContext`, `NonRetryableError`
  and the four `EngineRun*Error` exceptions, with the old workflow engine of the server (#445).
  Use `continua.run` and `@continua.tool` for durable tool calls.
- A slow server no longer makes your code wait: one background thread sends all batches.
  Before, the call that filled a batch sent it (#245).
- New `max_queue_size=` argument (10,000 items). When the queue is full, new items are
  dropped and counted. Before, the queue grew without a limit. `ingest()` waits for space
  and drops nothing.
- `flush()` and `shutdown()` take a `timeout` and return a `FlushResult` with the items that
  were sent, failed, are pending, and were dropped since the last flush. `shutdown()` waits
  at most 30 seconds unless you pass another timeout. New `client.stats()` counts all items.
- A request has at most `batch_size` items, so one that the server refuses loses no more.
  After three requests in a row that fail with all their retries, the rest of that flush is
  dropped and counted.
- `408`, `429`, and a broken connection are retried, after the time of a `Retry-After`
  header if there is one. Before, such a batch was dropped at once.
- Items added after `shutdown()` are dropped. A forked child starts with an empty queue and
  its own connection. A `multiprocessing` child must call `flush()` before it ends: Python
  does not run exit handlers there, and full batches are no longer sent inside your calls.
- New `continua.run(name, key)` and `@continua.tool`: a program that died and runs again
  with the same key gets the recorded results of its tool calls, and a write that may have
  run waits for a decision of the user. See
  [Durable runs](https://www.continua.in/docs/sdk/python/durable-runs).
- New `continua.mcp.wrap(session)`: the tool calls of an MCP client are steps of the
  `continua.run` around them, with the same step names as in `continua mcp wrap` (#607).
- New `continua.wrap(client)` for the clients of Anthropic and OpenAI: the answers of the model
  are steps of the run too. A program that runs again gets the same answers, so it makes the
  same tool calls (#608).
- New `continua.run(..., on_failure="undo")`: when the block raises, the writes of the run are
  undone, the last one first. The policy of the server says how to undo a tool (#609).
- A tool call that waits for an approval gets your decision also after a restart of the program.
  A rejection raises `GateRejectedError` (#609).
- Fixed: a trace keeps the input that `set_input()` sets inside the `with TraceContext(...)`
  block. Before, only an input set before the block was sent. A string with a lone surrogate, for
  example from JSON that was cut inside an emoji, no longer drops its record: the surrogate
  becomes U+FFFD (#767).

## 0.2.0

Breaking change: the SDK no longer takes an API key. The Continua server has no
API keys; it picks the project from the request.

- `Continua`, `Continua.init()`, `EngineControlClient`, and `ActivityWorker` drop the
  `api_key` argument and no longer send `X-API-Key`. `Continua.init()` works with no
  argument: it sends to `http://localhost:8080`, and the server writes to its
  `default` project.
- New `project=` argument, sent as `X-Continua-Project`. The server creates the
  project on first use.
- New `token=` argument, sent as `Authorization: Bearer <token>`, for a server with
  `CONTINUA_AUTH_TOKEN` set.
- `endpoint`, `project`, and `token` default to `CONTINUA_ENDPOINT`, `CONTINUA_PROJECT`,
  and `CONTINUA_AUTH_TOKEN`. An argument wins over its environment variable.
- `Continua(...)` and `Continua.init(...)` take `endpoint` as their first positional
  argument. An endpoint that does not start with `http://` or `https://`, such as an
  old API key passed by position, raises `ValueError`.
- New `resolve_connection()` returns the URL and headers that the clients use, for
  your own REST requests to the same server and project.

Breaking change: ingest is synchronous only. The server answers a batch after it
stores it, so data from a finished `flush()` can be read back at once.

- `Continua` and `Continua.init()` drop the `ingest_mode` argument. The client sends
  neither `sync=true` nor `X-Continua-Async-Version`.
- `Continua.wait_for_batch()` is gone, with the server's `GET /v1/ingest/batches/{id}`.

To upgrade, remove `api_key=...` and `ingest_mode=...` from every call, and remove
calls to `wait_for_batch()`. If you sent data to a project other than `default`,
pass `project=` or set `CONTINUA_PROJECT`.

New: the release wheels for macOS, Linux, and Windows on amd64 and arm64 also contain the
Continua server, as the `continua` command (#465). The server and the SDK have the same
version. An install on another platform, or from source, gives only the SDK and no `continua`
command.

Fixed: one value that JSON cannot encode, such as a `datetime`, a set, or `NaN`, no
longer drops the whole batch (#640).

- The client converts such a value when it sends the record. See "Ingest" in the
  README for the conversions.
- The cost, the token counts, `sequence`, and `depth` stay JSON numbers, also for
  a `Decimal` or a NumPy integer.
- A NUL character in a string becomes U+FFFD, so one such string no longer makes
  the server reject the whole request.
- A record that still cannot be encoded is dropped alone and logged. The rest of
  the batch is sent.
- The client sends each request body as the bytes it measured, and a retry sends
  the same bytes.
- `SpanContext.set_error()` takes an exception as well as a string, and stores
  `"TypeName: message"`.

Fixed: a wall clock that steps back during a trace or span (an NTP correction, a VM
resume) no longer gives an `end_time` before `start_time`. The server rejects such a
record, and the client dropped the whole chunk with it (#660).

- `start_time` comes from the wall clock. `end_time` is `start_time` plus the time
  measured by `time.monotonic()`, so it is never before `start_time`.
