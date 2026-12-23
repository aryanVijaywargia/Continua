"""Tests of continua.mcp.wrap against the scripted journal of tests/test_run.py.
tests/test_mcp_e2e.py has the tests with real servers.
"""

from __future__ import annotations

from typing import Any

import anyio
import mcp
import pytest
from mcp import types

import continua
from tests.test_run import FakeJournal, journal

__all__ = ["journal"]  # a fixture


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


@pytest.mark.parametrize("code", [408, -32000, -32001])
async def test_an_error_without_an_answer_leaves_the_call_in_doubt(
    journal: FakeJournal, code: int
) -> None:
    lost = rpc_error(code, "no answer")
    async with continua.run("agent", key="k"):
        with pytest.raises(type(lost)) as raised:
            await call(continua.mcp.wrap(Session(lost), server="notes"))
    assert raised.value is lost
    assert journal.steps[0]["status"] == "in_doubt"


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
    "error", [anyio.ClosedResourceError(), rpc_error(32600, "Session terminated")]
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
