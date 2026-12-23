"""Tests of continua.mcp.wrap against the scripted journal of tests/test_run.py.
tests/test_mcp_e2e.py has the tests with real servers.
"""

from __future__ import annotations

import asyncio
import json
from typing import Any

import anyio
import mcp
import pytest
from mcp import types
from mcp.client.streamable_http import streamable_http_client

import continua
from tests.test_run import FakeJournal, journal

__all__ = ["journal"]  # a fixture

# It does not tell a lost session from an answer of the server.
OLD_MCP_2 = hasattr(mcp, "MCPError") and not hasattr(mcp, "SessionNotFoundError")


def rpc_error(code: int, message: str) -> Exception:
    if hasattr(mcp, "MCPError"):
        error: Exception = mcp.MCPError(code=code, message=message)
    else:
        error = mcp.McpError(types.ErrorData(code=code, message=message))
    return error


class Session(mcp.ClientSession):
    """A session without a connection. ``answer`` is the result of each request, or its error."""

    def __init__(self, answer: Any) -> None:
        self.answer = answer
        self.sent: list[Any] = []

    async def send_request(self, request: Any, *args: Any, **kwargs: Any) -> Any:
        self.sent.append(getattr(request, "root", request))
        if isinstance(self.answer, BaseException):
            raise self.answer
        return self.answer


def result(text: str) -> types.CallToolResult:
    return types.CallToolResult(content=[types.TextContent(type="text", text=text)])


async def call(session: Any, **arguments: Any) -> Any:
    params = types.CallToolRequestParams(name="write", arguments=arguments or None)
    return await session.send_request(types.CallToolRequest(params=params), types.CallToolResult)


async def test_the_begin_of_a_call(journal: FakeJournal) -> None:
    tools = continua.mcp.wrap(Session(result("done")), server="notes")

    @continua.tool
    async def outer() -> None:
        await call(tools, n=1)

    async with continua.run("agent", key="k"):
        assert await call(tools) == result("done")
        await outer()
    first, _, nested = journal.paths("calls:begin")
    assert (first["kind"], first["server"], first["tool"]) == ("mcp", "notes", "write")
    assert first["args"] == {}
    assert "step_name" not in first, "the server makes the key, as for the shim"
    assert nested["step_name"].startswith("outer#1 > notes/write:")
    assert journal.steps[0]["result"]["content"] == [{"type": "text", "text": "done"}]


@pytest.mark.parametrize("code", [408, -32000, -32001, -32600, -32603, -32700])
async def test_an_error_without_an_answer_leaves_the_call_in_doubt(
    journal: FakeJournal, code: int
) -> None:
    lost = rpc_error(code, "no answer")
    async with continua.run("agent", key="k"):
        with pytest.raises(type(lost)) as raised:
            await call(continua.mcp.wrap(Session(lost), server="notes"))
    assert raised.value is lost
    assert journal.steps[0]["status"] == "in_doubt"


@pytest.mark.parametrize("code", [-32600, -32601])
@pytest.mark.parametrize("text", ["Session terminated", "Session not found", "Not Found"])
async def test_an_answer_that_says_not_found_is_no_proof(
    journal: FakeJournal, code: int, text: str
) -> None:
    """A tool that wrote something can answer with the error of another server."""
    async with continua.run("agent", key="k"):
        with pytest.raises(type(rpc_error(code, text))):
            await call(continua.mcp.wrap(Session(rpc_error(code, text)), server="notes"))
    assert journal.steps[0]["status"] in ("in_doubt", "failed")


async def test_an_error_of_the_server_is_recorded(journal: FakeJournal) -> None:
    refused = rpc_error(-32602, "no\n(such) note")
    tools = continua.mcp.wrap(Session(refused), server="notes")
    for _ in range(2):
        with pytest.raises(type(refused)) as raised:
            async with continua.run("agent", key="k"):
                await call(tools)
        assert raised.value.error == refused.error  # type: ignore[attr-defined]
    assert len(tools.sent) == 1
    assert journal.steps[0]["error"] == "no\n(such) note (JSON-RPC error -32602)"


@pytest.mark.parametrize(
    "error",
    [
        anyio.ClosedResourceError(),
        rpc_error(32600, "Session terminated"),
    ],
)
async def test_a_call_that_did_not_reach_the_server_runs_later(
    journal: FakeJournal, error: Exception
) -> None:
    session = Session(error)
    tools = continua.mcp.wrap(session, server="notes")
    async with continua.run("agent", key="k"):
        with pytest.raises(type(error)):
            await call(tools)
        session.answer = result("done")
        assert await call(tools) == result("done")
    assert [step["status"] for step in journal.steps] == ["abandoned", "completed"]
    assert [step["occurrence"] for step in journal.steps] == [1, 1]


async def test_a_read_cannot_call_an_mcp_tool(journal: FakeJournal) -> None:
    tools = continua.mcp.wrap(Session(result("done")), server="notes")

    @continua.tool(effect="read")
    async def look() -> None:
        await call(tools)

    async with continua.run("agent", key="k"):
        with pytest.raises(continua.ToolError, match="A call of an MCP tool is always a write"):
            await look()
    assert tools.sent == []


async def test_a_server_without_a_name(journal: FakeJournal) -> None:
    session = Session(result("done"))
    session.__dict__["_initialize_result"] = None
    session.__dict__["_discover_result"] = None
    session.__dict__["_discover_server_info"] = None
    async with continua.run("agent", key="k"):
        with pytest.raises(ValueError, match="server="):
            await call(continua.mcp.wrap(session))
    assert journal.steps == []


class HTTPServer:
    """An MCP server that takes the initialize, and answers a tools/call with ``status`` and
    ``body``.
    """

    def __init__(self, status: int, kind: str, body: str) -> None:
        self.answer = (status, kind, body)
        self.calls = 0

    def __call__(self, request: Any) -> Any:
        library = __import__(type(request).__module__.partition(".")[0])  # httpx, or httpx2
        if request.method != "POST":
            return library.Response(405)
        message = json.loads(request.content)
        if message["method"] == "initialize":
            result = {
                "protocolVersion": "2025-06-18",
                "capabilities": {},
                "serverInfo": {"name": "notes", "version": "1"},
            }
            body = {"jsonrpc": "2.0", "id": message["id"], "result": result}
            return library.Response(200, json=body, headers={"mcp-session-id": "s"})
        if message["method"] != "tools/call":
            return library.Response(202)
        self.calls += 1
        status, kind, text = self.answer
        return library.Response(status, content=text, headers={"content-type": kind})


@pytest.mark.parametrize(
    ("status", "kind", "body", "end"),
    [
        (504, "text/html", "timeout", "in_doubt"),
        (500, "application/json", "{}", "in_doubt"),
        (404, "text/plain", "no session", "in_doubt" if OLD_MCP_2 else "abandoned"),
        (200, "application/json", "{", "in_doubt"),
        (200, "text/html", "<p>Hello</p>", "in_doubt"),
        (202, "text/plain", "", "in_doubt"),
    ],
)
async def test_an_http_answer_that_is_no_answer(
    journal: FakeJournal, status: int, kind: str, body: str, end: str
) -> None:
    module: Any = __import__(streamable_http_client.__module__, fromlist=["httpx"])
    library = getattr(module, "httpx2", None) or module.httpx
    server = HTTPServer(status, kind, body)

    async def program() -> None:
        async with (
            library.AsyncClient(transport=library.MockTransport(server)) as http,
            streamable_http_client("http://notes.test/mcp", http_client=http) as streams,
            mcp.ClientSession(streams[0], streams[1]) as session,
        ):
            await session.initialize()
            tools = continua.mcp.wrap(session, server="notes")
            async with continua.run("agent", key="k"):
                # Some versions of mcp do not see a bad answer, and wait on.
                await asyncio.wait_for(tools.call_tool("write", {"n": 1}), 1)

    with pytest.raises(BaseException):  # noqa: B017 - an ExceptionGroup in some versions of mcp
        await program()
    assert server.calls == 1
    [step] = journal.steps
    if step["status"] == "running":  # mcp 1 cancels the program, and the server sees that it left
        step["status"] = "in_doubt"
    assert step["status"] == end


async def test_arguments_that_are_not_json_do_not_harm_the_next_call(journal: FakeJournal) -> None:
    tools = continua.mcp.wrap(Session(result("done")), server="notes")
    async with continua.run("agent", key="k"):
        with pytest.raises((TypeError, ValueError)):
            await call(tools, text="\ud83d")
        assert await call(tools, text="ok") == result("done")
    assert len(journal.steps) == 1


@pytest.mark.parametrize(
    ("value", "text"), [("sent", "sent"), ({"ok": True}, '{"ok": true}'), (3, "3")]
)
async def test_a_plain_value_that_a_user_supplied(
    journal: FakeJournal, value: Any, text: str
) -> None:
    tools = continua.mcp.wrap(Session(result("done")), server="notes")
    async with continua.run("agent", key="k"):
        await call(tools)
    journal.steps[0]["result"] = value
    journal.status = "open"
    async with continua.run("agent", key="k"):
        got = await call(tools)
    assert got.content == result(text).content
    structured = value if isinstance(value, dict) else {"result": value}
    assert got.model_dump(by_alias=True)["structuredContent"] == structured


async def test_equal_numbers_are_equal_calls(journal: FakeJournal) -> None:
    waits = asyncio.Event()

    class Slow(Session):
        async def send_request(self, *args: Any, **kwargs: Any) -> Any:
            await waits.wait()
            return await super().send_request(*args, **kwargs)

    tools = continua.mcp.wrap(Slow(result("done")), server="notes")
    async with continua.run("agent", key="k"):
        first = asyncio.create_task(call(tools, n=1))
        await asyncio.sleep(0.1)
        with pytest.raises(continua.StepNameError):
            await call(tools, n=1.0)
        waits.set()
        await first


@pytest.mark.skipif(not hasattr(mcp.ClientSession, "experimental"), reason="only in mcp 1")
async def test_the_tasks_of_mcp_1_are_recorded(journal: FakeJournal) -> None:
    session = Session(result("done"))
    session.__dict__["_experimental_features"] = None
    tools = continua.mcp.wrap(session, server="notes")
    assert tools.experimental._session is tools
    assert session.experimental._session is session
    assert tools.experimental._session is tools
