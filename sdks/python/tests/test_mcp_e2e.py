"""End-to-end tests of continua.mcp.wrap: a real MCP client, a real MCP server over stdio, and
the `continua` binary at CONTINUA_BIN (#607).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import asyncio
import contextlib
import os
import sys
from collections.abc import AsyncIterator, Iterator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

import mcp
import pytest
from mcp.client.stdio import StdioServerParameters, stdio_client

import continua
from tests.local_server import CONTINUA_BIN
from tests.test_run_e2e import (
    CrashError,
    Decider,
    asks_for,
    environment,
    get,
    key,
    post,
    run_of,
    server,
)

__all__ = ["environment", "key", "server"]  # fixtures

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")

RpcError: type[Exception] = getattr(mcp, "MCPError", None) or getattr(mcp, "McpError")  # noqa: B009


class Notebook:
    """The MCP server, and what its tools did."""

    def __init__(self, directory: Path) -> None:
        self.effects = directory / "effects.txt"
        script = Path(__file__).with_name("mcp_server.py")
        self.command = [sys.executable, str(script), str(self.effects)]

    def done(self) -> list[str]:
        return self.effects.read_text().split() if self.effects.exists() else []

    @asynccontextmanager
    async def connect(self, *front: str) -> AsyncIterator[mcp.ClientSession]:
        """Open a session. ``front`` is the command that stands before the one of the server."""
        command, *args = [*front, *self.command]
        parameters = StdioServerParameters(command=command, args=args, env=dict(os.environ))
        async with (
            stdio_client(parameters) as (read, write),
            mcp.ClientSession(read, write) as session,
        ):
            await session.initialize()
            yield session


@pytest.fixture
def notebook(tmp_path: Path) -> Iterator[Notebook]:
    yield Notebook(tmp_path)


def text(result: Any) -> str:
    found: str = result.content[0].text
    return found


ARGUMENTS: list[dict[str, Any] | None] = [
    None,
    {},
    {"b": 1, "a": {"d": [1, None, True], "c": None}},
    {"float": [1.0, 1e16, 1e-7, 0.1, -0.0, 1.5e300], "int": [2**53 + 1, 10**30, -5]},
    {"text": 'é "x" \\ \n \u2028 \x7f 😀 </script>', "é": 1, "😀": 2, "\uffff": 3},
]


async def test_the_step_keys_are_those_of_the_shim(
    server: str, notebook: Notebook, key: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    async with notebook.connect() as session:
        journaled = continua.mcp.wrap(session, server="notes")
        async with continua.run("agent", key=key):
            for arguments in [*ARGUMENTS, {}]:
                await journaled.call_tool("write", arguments)
    run = post(server, "/v1/runs", {"origin": "gateway", "name": "shim"})
    monkeypatch.setenv("CONTINUA_RUN_ID", run["id"])
    async with notebook.connect(CONTINUA_BIN, "mcp", "wrap", "--name", "notes", "--") as shim:
        for arguments in [*ARGUMENTS, {}]:
            await shim.call_tool("write", arguments)

    ours = run_of(server, "agent", key)["steps"]
    theirs = get(server, f"/v1/runs/{run['id']}")["steps"]
    assert len(ours) == len(ARGUMENTS) + 1
    names = ("step_key", "kind", "server", "tool", "args_hash", "effect", "status")
    assert [[step.get(n) for n in names] for step in ours] == [
        [step.get(n) for n in names] for step in theirs
    ]
    assert ours[1]["step_key"].startswith("notes/write:")
    assert ours[1]["step_key"].endswith("#2"), "no arguments are the arguments {}"


async def test_a_resume_repeats_no_call(notebook: Notebook, key: str) -> None:
    seen: list[list[Any]] = []

    async def agent(die: bool) -> None:
        async with notebook.connect() as session:
            tools = continua.mcp.wrap(session, server="notes")
            assert isinstance(tools, mcp.ClientSession)
            with contextlib.suppress(CrashError):
                async with continua.run("agent", key=key):
                    results: list[Any] = [
                        await tools.call_tool("write", {"n": 1}),
                        await tools.call_tool("write", {"n": 1}),
                        await tools.call_tool("fail", {"n": 2}),
                    ]
                    with pytest.raises(RpcError) as refused:
                        await tools.call_tool("refuse", {"n": 3})
                    seen.append([result.model_dump() for result in results])
                    seen[-1].append((str(refused.value), refused.value.error.code))  # type: ignore[attr-defined]
                    if die:
                        raise CrashError
                    await tools.call_tool("write", {"n": 4})

    await agent(die=True)
    assert notebook.done() == ["write", "write", "fail", "refuse"]
    await agent(die=False)
    assert notebook.done() == ["write", "write", "fail", "refuse", "write"]
    assert seen[0] == seen[1]
    assert seen[0][3] == ("No (such) note: {'n': 3}", -32602)


async def test_a_lost_answer_waits_for_a_decision(
    server: str, notebook: Notebook, key: str
) -> None:
    async with notebook.connect() as session:
        with pytest.raises(RpcError, match="Connection closed"):
            async with continua.run("agent", key=key):
                await continua.mcp.wrap(session, server="notes").call_tool("die", {})
    run = run_of(server, "agent", key)
    assert [step["status"] for step in run["steps"]] == ["in_doubt"]
    result = {"content": [{"type": "text", "text": "by hand"}]}
    decider = Decider(server, run["id"], verdict="supply_result", result=result)
    async with notebook.connect() as session, continua.run("agent", key=key):
        given = await continua.mcp.wrap(session, server="notes").call_tool("die", {})
        assert text(given) == "by hand"
    assert decider.gate["kind"] == "in_doubt"
    assert notebook.done() == ["die"]


async def test_the_result_of_edited_arguments_says_so(
    server: str, notebook: Notebook, key: str
) -> None:
    results: list[Any] = []
    for attempt in range(2):
        async with notebook.connect() as session:
            tools = continua.mcp.wrap(session, server="notes")
            with asks_for(server, "write", of="notes"), contextlib.suppress(CrashError):
                async with continua.run("agent", key=key) as run:
                    if attempt == 0:
                        Decider(server, run.run_id, verdict="approve", edited_args={"n": 2})
                    results.append(await tools.call_tool("write", {"n": 1}))
                    raise CrashError
    assert notebook.done() == ["write"]
    note = "Continua: a person edited the arguments of this call before it ran."
    assert text(results[0]) == note
    assert "2" in results[0].content[1].text
    assert results[0] == results[1]
    [step] = run_of(server, "agent", key)["steps"]
    assert note not in str(step["output"]), "the journal has the result of the server"


async def test_a_call_that_the_program_cancels_may_have_run(
    server: str, notebook: Notebook, key: str
) -> None:
    async with notebook.connect() as session:
        tools = continua.mcp.wrap(session, server="notes")
        with pytest.raises(asyncio.TimeoutError):
            async with continua.run("agent", key=key):
                await asyncio.wait_for(tools.call_tool("slow", {"n": 1}), 1.0)
        run = run_of(server, "agent", key)
        assert run["steps"][0]["status"] == "in_doubt"
        Decider(server, run["id"], verdict="reject", comment="no")
        async with continua.run("agent", key=key):
            with pytest.raises(continua.GateRejectedError, match="no"):
                await tools.call_tool("slow", {"n": 1})
    assert notebook.done() == ["slow"]


async def test_two_equal_calls_at_the_same_time(notebook: Notebook, key: str) -> None:
    async with notebook.connect() as session, continua.run("agent", key=key):
        tools = continua.mcp.wrap(session, server="notes")
        answers = await asyncio.gather(
            tools.call_tool("write", {"n": 1}),
            tools.call_tool("write", {"n": 1}),
            tools.call_tool("write", {"n": 2}),
            return_exceptions=True,
        )
    assert isinstance(answers[1], continua.StepNameError)
    assert text(answers[0]) == '{"n": 1}'
    assert text(answers[2]) == '{"n": 2}'
    assert notebook.done() == ["write", "write"]


async def test_the_calls_of_a_tool_have_numbers_of_their_own(
    server: str, notebook: Notebook, key: str
) -> None:
    """A resume does not run the tool that has a result, so it does not count what that made."""

    async def agent(die: bool) -> str:
        async with notebook.connect() as session:
            tools = continua.mcp.wrap(session, server="notes")

            @continua.tool
            async def archive() -> str:
                return text(await tools.call_tool("write", {"n": 1}))

            with contextlib.suppress(CrashError):
                async with continua.run("agent", key=key):
                    await archive()
                    if die:
                        raise CrashError
                    return text(await tools.call_tool("write", {"n": 1}))
        return ""

    assert await agent(die=True) == ""
    assert await agent(die=False) == '{"n": 1}'
    assert notebook.done() == ["write", "write"], "the second call is another one"
    inner = run_of(server, "agent", key)["steps"][1]
    assert inner["step_key"].startswith("archive#1 > notes/write:")
    assert (inner["kind"], inner["server"], inner["tool"]) == ("mcp", "notes", "write")


async def test_a_fork_goes_live_after_the_calls_of_a_served_tool(
    server: str, notebook: Notebook, key: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    async def agent(more: bool) -> None:
        async with notebook.connect() as session, continua.run("agent", key=key):
            tools = continua.mcp.wrap(session, server="notes")

            @continua.tool
            async def archive() -> str:
                return text(await tools.call_tool("write", {"n": 1}))

            await archive()
            if more:
                await tools.call_tool("write", {"n": 2})

    await agent(more=False)
    source = run_of(server, "agent", key)
    fork = post(server, f"/v1/runs/{source['id']}/fork", {})
    monkeypatch.setenv("CONTINUA_RUN_ID", fork["run"]["id"])
    await asyncio.wait_for(agent(more=True), 20)
    assert notebook.done() == ["write", "write"]


async def test_outside_of_a_run_the_calls_go_to_the_server(notebook: Notebook) -> None:
    async with notebook.connect() as session:
        tools = continua.mcp.wrap(session, server="notes")
        await tools.call_tool("write", {"n": 1})
        assert len((await tools.list_tools()).tools) == 5
        with pytest.raises(TypeError, match="wrapped already"):
            continua.mcp.wrap(tools)
    with pytest.raises(TypeError, match=r"not a dict"):
        continua.mcp.wrap({})
    assert notebook.done() == ["write"]


@pytest.mark.skipif(not hasattr(mcp, "Client"), reason="mcp 2 has the Client")
async def test_the_client_of_mcp_2(server: str, notebook: Notebook, key: str) -> None:
    command, *args = notebook.command
    client = mcp.Client(StdioServerParameters(command=command, args=args), mode="legacy")
    async with continua.mcp.wrap(client) as tools, continua.run("agent", key=key):
        assert text(await tools.call_tool("write", {"n": 1})) == '{"n": 1}'
    step = run_of(server, "agent", key)["steps"][0]
    assert step["server"] == "notebook", "the name that the server gives itself"
