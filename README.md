# Continua

See what your AI agent actually did, on your own machine.

[![release](https://img.shields.io/github/v/release/aryanVijaywargia/Continua)](https://github.com/aryanVijaywargia/Continua/releases) [![pypi](https://img.shields.io/pypi/v/continua-sdk?label=pypi)](https://pypi.org/project/continua-sdk/) [![platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)](#install) [![license](https://img.shields.io/github/license/aryanVijaywargia/Continua)](LICENSE)

[Why Continua](#why-continua) • [How it works](#how-it-works) • [Install](#install) • [Trace your agent](#trace-your-agent) • [Commands](#everyday-commands) • [Your data](#your-data) • [Docs](https://www.continua.in/docs)

<p align="center"><a href="https://cdn.jsdelivr.net/gh/aryanVijaywargia/Continua@main/assets/continua-intro.mp4"><img src="./assets/continua-intro.webp" width="640" title="Watch with sound" alt="Animation in one continuous shot. The Continua logo opens into the tree of an agent run: plan, then search_docs, search_web and read_file at the same time. search_web fails and runs again, then write_answer ends the run. The lines fall into the trace view, and the failed step opens to show its input and a TimeoutError after 1,300 ms. The view moves back over many runs, and the filter Only traces with failed steps finds the runs that had a failure. Two runs are compared: 4.20s and 3.25s. The faster run plays again with no failure and closes into the logo, with the line: Know what your agent actually did." /></a></p>

Continua is a free, open-source tool that records what your AI agent does and shows it to you step by step. Each run becomes a trace: the model calls and tool calls it made, with their inputs, outputs, errors and timing. You install one program, it stores everything in one file on your computer, and there's no account to make.

## Why Continua

If you build agents, some of this will sound familiar:

- **The answer is wrong and the logs don't say why.** The cause is often five steps earlier, in a tool that returned nothing or a prompt that lost half its context. Continua keeps the input and output of each step you record, so you can read back to the point where things went wrong.
- **A step failed and the agent carried on.** The run looks fine from the outside. Continua marks the failed step in red and counts it in the run's header, even when the run itself completed. If the whole run failed, it opens right at the failed step, with the error message next to it.
- **You changed a prompt and can't tell what else changed.** Put both runs in the same session and compare them side by side. You see the steps of both runs next to each other, with the difference in time, tokens and cost.
- **You have hundreds of runs and need the broken ones.** Filter for traces with failed steps, or search by name, user or session. The filters are part of the page address, so you can bookmark a view.
- **You don't want to set up a tracing stack to debug a script.** Continua is a single program. It needs no database server, no API key and no cloud service.

<p align="center">
  <img src="./assets/screenshots/debugger-hero.png" alt="A failed run in Continua. The trace opens at the failed step, dependency_health_probe, with a waterfall of the steps on the left and the error of the step on the right." />
</p>

## How it works

1. **You start Continua.** Run `continua` in a terminal. It serves the app on your machine, at `http://127.0.0.1:8080`, and waits for data.
2. **Your agent sends its steps.** Add a few lines with the Python SDK, or point an app that already uses OpenTelemetry at Continua.
3. **You open the run.** The app shows each step on a timeline. Click one to read its input, its output and its error. A run that's still going updates while you watch.
4. **You fix it and compare.** Run the agent again in the same session, then compare the old run with the new one.

A few words you'll see in the app: a **trace** is one run of your agent, a **span** is one step in that run, and a **session** groups runs that belong together, such as one conversation. A **project** keeps the traces of one app apart from the others.

## Install

On macOS or Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/aryanVijaywargia/Continua/main/install.sh | sh
```

The script downloads the latest release, checks its checksum and puts `continua` in `~/.local/bin`. It doesn't use sudo. If that folder isn't on your `PATH`, the script prints the line to add.

You can also get it in one of these ways:

- **With pip.** `pip install continua-sdk` gives you the `continua` command and the Python SDK together. It works on macOS, Linux and Windows, and needs Python 3.10 or later.
- **With Homebrew.** Run `brew update` first, because this needs Homebrew 7.0.11 or later:

  ```bash
  brew tap aryanvijaywargia/continua https://github.com/aryanVijaywargia/Continua
  brew install aryanvijaywargia/continua/continua
  ```

- **With Go.** For the releases after 0.2.0: `go install github.com/aryanvijaywargia/continua/cmd/continua@latest`. It needs Go 1.25 or later.
- **As a download.** The [releases page](https://github.com/aryanVijaywargia/Continua/releases) has archives for macOS, Linux and Windows.

Now start Continua:

```bash
continua --open
```

Your browser opens the console. Load three sample runs from a second terminal:

```bash
continua demo
```

Open the link that it prints. Click `incident_triage_agent`, the one that failed, to see what a broken run looks like.

## Trace your agent

### With Python

Install the SDK in your project with `pip install continua-sdk`, if you haven't already. Then mark the function that runs your agent with `@trace`, and wrap each step in a `span`:

```python
from continua import Continua, span, trace

Continua.init()


@trace(name="support-agent")
def answer(question: str) -> str:
    with span("search_docs", kind="tool") as s:
        s.set_input({"query": question})
        docs = ["Open Settings and choose Reset password."]  # your search goes here
        s.set_output({"docs": docs})

    with span("write_answer", kind="llm") as s:
        s.set_input({"question": question, "docs": docs})
        reply = docs[0]  # your model call goes here
        s.set_output({"answer": reply})
        return reply


answer("How do I reset my password?")
```

Run it while Continua is running, and `support-agent` shows up in the `default` project. If you don't see it, pick `default` in the project menu at the top left.

To compare two runs later, give them the same session. Replace the last line of the script with this, and run it twice:

```python
from continua import session

with session("password-reset-test"):
    answer("How do I reset my password?")
```

The [Python SDK guide](https://www.continua.in/docs/sdk/python/overview) covers sessions, token counts, cost and events.

### With OpenTelemetry

If your app already sends OpenTelemetry traces, you don't need the SDK. Set two variables and restart the app:

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:8080
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
```

Many OpenTelemetry libraries leave out prompts and outputs by default. If your steps look empty, turn that on in the library's settings.

This is also the way to trace an agent in TypeScript or another language, because the only SDK today is the Python one. The [OpenTelemetry guide](https://www.continua.in/docs/guides/opentelemetry) has examples for Python and Node.js.

> [!TIP]
> Continua uses port 8080. If another program has that port, Continua takes the next free one and prints its address. Send your traces to that address: set `CONTINUA_ENDPOINT` for `continua demo` and the Python SDK, or `OTEL_EXPORTER_OTLP_ENDPOINT` for OpenTelemetry.

## Everyday commands

| Command | What it does |
|---|---|
| `continua` | Starts Continua. Add `--open` to open it in your browser |
| `continua demo` | Loads three sample runs into the `demo` project |
| `continua doctor` | Checks the version, the data file and the port |
| `continua export <trace>` | Writes one trace to a file that you can send to a teammate. `<trace>` is the ID in the trace's page address |
| `continua reset` | Deletes all your traces. It asks first |

To open an exported trace, your teammate needs only `continua` and the file. [Share a trace file](https://www.continua.in/docs/guides/share-a-trace) shows how.

## Your data

**Where is it?** In one SQLite file on your machine, `~/.continua/continua.db`. Set `CONTINUA_HOME` to keep it in another folder.

**Who can read it?** By default Continua listens only on your own machine, so other computers can't reach it. If you set `HOST` to open it to your network, you must also set `CONTINUA_AUTH_TOKEN`. Continua doesn't start without it, and then every request for data needs that token.

**Are prompts and outputs hidden?** No. Continua stores what your agent sends as plain text and doesn't mask secrets or personal data, so read a trace before you share it.

**Is there a size limit?** Continua cuts any single input or output at 64 KB, and the app tells you when it did.

## Agent runs that survive a crash (preview)

Continua can also save each tool call that your agent makes through MCP or the Python SDK. When a run stops halfway and you start it again, it gets the results it already had, and a write that may have run is not sent a second time. The runs show up in the same app, on the page **Runs**.

This part is a preview, and its API can still change. If you want to try it, the guide for [Claude Code](https://www.continua.in/docs/guides/agents/claude-code) shows the setup.

## Project status

Continua is in alpha. Tracing, the app, run comparison and the Python SDK work today. There is no TypeScript SDK yet, and you can't re-run a recorded trace against new code or a new model. The [roadmap](https://www.continua.in/docs/roadmap) lists what is ready, what is a preview and what comes next.

## Learn more

- The [quickstart](https://www.continua.in/docs/guides/quickstart) takes you from the install to your first trace.
- The [installation guide](https://www.continua.in/docs/guides/installation) lists every setting, and shows how to build Continua from source.
- The [tour of the debugger](https://www.continua.in/docs/debugger/overview) explains each page of the app.
- The [architecture overview](https://www.continua.in/docs/concepts/overview) shows how Continua is built and stores data.
- [`contracts/openapi/openapi.yaml`](contracts/openapi/openapi.yaml) describes the REST API.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) covers building, testing and releasing Continua.

Found a bug or missing something? [Open an issue](https://github.com/aryanVijaywargia/Continua/issues).

## License

Continua is free and open source under the [MIT license](LICENSE).
