# Continua SDK for Python

Python SDK for Continua — the self-hosted durable execution engine with built-in
observability for AI agents. Sends traces, spans, sessions, events, and engine-control
requests to a Continua server.
The SDK's engine surface covers remote activity execution (`ActivityWorker`/`@activity`)
and run control (`EngineControlClient`) only; workflow authoring remains in Go.

## Installation

```bash
pip install continua-sdk
```

This page describes 0.2.0. The wheel for macOS 12 or later, Linux, or Windows, on amd64 or
arm64, also contains the Continua server with the debugger UI. One install gives
`import continua` and the `continua` command, and both have the same version.

On any other platform, and when pip builds the package from source, you get the client
library only, and no `continua` command. Get the server with Homebrew, with `install.sh`, or
from the releases page: see the
[installation guide](https://www.continua.in/docs/guides/installation).
You can also build it from source.

On Linux, and with some Python builds on macOS such as conda, `pip install --user` of a
platform wheel replaces a `continua` that `install.sh` put in `~/.local/bin`, and
`pip uninstall` then removes it.

## Quick Start

Start a Continua server on your machine (run `continua`), then initialize the client once at
process startup. With no argument, the client sends to `http://localhost:8080`
and the server writes to its `default` project:

```python
from continua import Continua, span, trace

Continua.init()


@trace(name="answer_question")
def answer_question(question: str) -> str:
    with span("retrieve_context", kind="tool") as s:
        s.set_input({"question": question})
        context = "retrieved context"
        s.set_output({"context": context})

    with span("call_model", kind="llm") as s:
        s.set_input({"question": question, "context": context})
        answer = "model answer"
        s.set_output({"answer": answer})
        return answer
```

## Durable runs

`continua.run` makes the calls of `@continua.tool` functions durable. When the program dies,
run it again with the same key: the calls that finished return their recorded results and do
not run again.

```python
import continua


@continua.tool
def refund(order_id: str) -> str:
    return payments.refund(order_id)


with continua.run("refund-agent", key="ticket-17"):
    refund("order-1")
```

`continua.wrap(client)` does the same for the answers of an Anthropic or OpenAI client, and
`continua.mcp.wrap(session)` for the tool calls of an MCP client. See the
[quickstart](https://www.continua.in/docs/guides/resume-an-agent), the
[guide](https://www.continua.in/docs/sdk/python/durable-runs) and
[`examples/support_agent.py`](examples/support_agent.py), an agent that works with Claude.

## Configuration

`Continua.init()`, `EngineControlClient`, and `ActivityWorker` take the same three
settings. An argument wins over its environment variable.

| Argument | Environment variable | Default | Effect |
| --- | --- | --- | --- |
| `endpoint` | `CONTINUA_ENDPOINT` | `http://localhost:8080` | Server URL |
| `project` | `CONTINUA_PROJECT` | the server's `default` project | Sent as `X-Continua-Project`; the server creates the project on first use |
| `token` | `CONTINUA_AUTH_TOKEN` | none | Sent as `Authorization: Bearer <token>`; needed only when the server has `CONTINUA_AUTH_TOKEN` set |

```python
Continua.init(
    endpoint="http://continua.internal:8080",
    project="checkout-agent",
    token="...",
)
```

A server on a loopback address needs no credential. A server on any other
address requires the bearer token. The endpoint must start with `http://` or
`https://`; any other value raises `ValueError`.

To send your own REST requests to the same server and project, call
`resolve_connection()`. It applies the same rules and returns the URL and headers:

```python
import httpx
from continua import resolve_connection

endpoint, headers = resolve_connection()
traces = httpx.get(f"{endpoint}/api/traces", headers=headers).json()
```

## Ingest

The client sends traces, spans, and events in batches, every `flush_interval`
seconds or when `batch_size` items are queued. A background thread sends them, so
your code does not wait. The queue holds at most `max_queue_size` items (10,000);
when it is full, new items are dropped, except those of `ingest()`, which waits.
`client.stats()` counts the items that were
sent, failed, and dropped.

`flush(timeout=...)` sends what is queued now and returns how many items were sent,
failed, are still pending, and were dropped. `shutdown(timeout=...)` does the same and closes the
client. The client calls it when the program exits, and waits at most 30 seconds.
The server answers a batch only after it stores it, so data from a finished
`flush()` can be read back at once.

Inputs, outputs, and metadata can hold values that JSON cannot encode. The client
converts them when it sends the record: a `datetime` becomes ISO 8601 text, a set
becomes a list, a dataclass or Pydantic model becomes an object, a NumPy array
becomes a list, and `NaN` or infinity becomes `null`. A `Decimal` becomes its
exact text. Other values become `str(value)`. A NUL character in a string becomes
U+FFFD, because the server rejects a request with a NUL. A lone surrogate also
becomes U+FFFD.

The cost, the token counts, `sequence`, and `depth` stay JSON numbers: a
`Decimal` there becomes a float, a NumPy integer becomes an int, and a value
that is not a finite number becomes `null`.

If a record still cannot be encoded, the client drops only that record and logs
an `ERROR` on the `continua` logger. The rest of the batch is sent.

## Development

```bash
# From sdks/python
uv sync

uv run pytest

uv run mypy src/

uv build
```

None of these commands needs the `continua` binary. `uv build` makes the sdist and the
pure-Python wheel.

### Engine worker E2E test

`tests/test_worker_e2e_integration.py` exercises a live Python `ActivityWorker`
against the Go engine remote activity REST endpoints. Run it with
`CONTINUA_ENDPOINT` pointing at a local platform server. The same database must
also have `continua-engine migrate up` applied and `continua-engine serve` running.

## Publishing

`scripts/build_wheels.py` builds the release wheels from the binaries that GoReleaser made.
See [Python package](https://github.com/aryanVijaywargia/Continua/blob/main/CONTRIBUTING.md#python-package)
in CONTRIBUTING.md for the version rule and the upload to PyPI.
