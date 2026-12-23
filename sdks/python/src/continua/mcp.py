"""``continua.mcp.wrap``: the tool calls of an MCP client are steps of the run around them."""

from __future__ import annotations

import functools
import re
from typing import Any, TypeVar

from ._run import Call, Execute, Failed, Recorded, current_pass, text_of
from .exceptions import ResultNotRecordedError

T = TypeVar("T")

# The codes of the errors that the MCP client makes itself when no answer came: the connection
# closed, or the time was over (408 before mcp 2). A server can use them too.
_NO_ANSWER = (-32000, -32001, 408)
# What mcp 1 says when the server does not know the session any more.
_SESSION_ENDED = 32600
_WITHOUT = "To call it without the journal, use the client from before wrap."
# How `continua mcp wrap` records a JSON-RPC error too.
_RPC_ERROR = re.compile(r"(.*) \(JSON-RPC error (-?\d+)\)", re.DOTALL)


def wrap(session: T, server: str | None = None) -> T:
    """Record the tool calls of an MCP client as steps of the ``continua.run`` around them.

        async with ClientSession(read, write) as session:
            await session.initialize()
            session = continua.mcp.wrap(session, server="github")
            async with continua.run("agent", key="ticket-17"):
                await session.call_tool("create_issue", {"title": "Broken link"})

    A call that has a recorded result returns it, and does not go to the server. Each MCP tool
    counts as a write. Outside of a run, the calls go to the server as they are. So does
    everything else that the client does.

    The steps are those of ``continua mcp wrap --name github``. Use one of the two for a server,
    not both.

    Args:
        session: An ``mcp.ClientSession``, or an ``mcp.Client`` of mcp 2. It stays usable, and its
            own calls are not recorded
        server: The name of the server in Continua. The same call has the same name in each pass.
            Defaults to the name that the server gives itself, which only mcp 2 tells

    Returns:
        A client of the same type on the same connection.
    """
    import mcp

    kind: Any = type(session)
    if issubclass(kind, _Journaled):
        raise TypeError("This MCP client is wrapped already")
    if isinstance(session, mcp.ClientSession):
        wrapped = _session_type(kind, server)
    elif isinstance(session, getattr(mcp, "Client", ())):
        wrapped = _client_type(kind, server)
    else:
        raise TypeError(
            f"continua.mcp.wrap takes an mcp.ClientSession or an mcp.Client, not a {kind.__name__}"
        )
    journaled: T = object.__new__(wrapped)
    # One state for both: the task that reads the answers belongs to the other one.
    journaled.__dict__ = session.__dict__
    return journaled


class _Journaled:
    """Marks a wrapped client."""


@functools.cache
def _client_type(base: type[Any], server: str | None) -> type[Any]:
    class JournaledClient(_Journaled, base):  # type: ignore[misc]
        @property
        def session(self) -> Any:
            return wrap(super().session, server)

    return JournaledClient


@functools.cache
def _session_type(base: type[Any], server: str | None) -> type[Any]:
    class JournaledSession(_Journaled, base):  # type: ignore[misc]
        # call_tool ends here. It checks the result against the schema of the tool after this, so
        # the journal has a result that does not fit.
        async def send_request(
            self, request: Any, result_type: Any, *args: Any, **kwargs: Any
        ) -> Any:
            send = super().send_request
            if getattr(request, "root", request).method != "tools/call":
                return await send(request, result_type, *args, **kwargs)
            # As the client sends it.
            sent = request.model_dump(by_alias=True, mode="json", exclude_none=True)["params"]
            tool = sent["name"]
            run = current_pass(tool, _WITHOUT)
            if run is None:
                return await send(request, result_type, *args, **kwargs)
            call = run.start_mcp(server or _name_of(self), tool, sent.get("arguments") or {})
            with call:
                answer = await run.journal.adrive(call.begin())
                if isinstance(answer, Recorded):
                    return _validate(result_type, answer.value)
                if isinstance(answer, Failed):
                    raise call.failed(_error(call, answer.reason))
                request = _edit(request, answer)
                call.started = True
                result = None
                try:
                    result = await send(request, result_type, *args, **kwargs)
                except Exception as error:
                    _record(call, error)
                else:
                    value = result.model_dump(by_alias=True, mode="json", exclude_none=True)
                    call.returned(value, is_error=value.get("isError", False))
                await run.journal.adrive(call.settle())
                return result

    return JournaledSession


def _name_of(session: Any) -> str:
    info = getattr(session, "server_info", None)
    if info is None or not info.name:
        raise ValueError(
            "The MCP server does not say its name here. Give it one: "
            'continua.mcp.wrap(session, server="...")'
        )
    name: str = info.name
    return name


def _edit(request: Any, answer: Execute) -> Any:
    """Return the request with the arguments that a user changed at a gate."""
    if answer.edited is None:
        return request
    request = request.model_copy(deep=True)
    getattr(request, "root", request).params.arguments = answer.edited
    return request


def _validate(result_type: Any, value: Any) -> Any:
    if hasattr(result_type, "model_validate"):
        return result_type.model_validate(value)
    return result_type.validate_python(value, by_name=False)  # a TypeAdapter


def _record(call: Call, error: Exception) -> None:
    """Record a call that raised. The program gets the error as it is."""
    import anyio

    code = getattr(getattr(error, "error", None), "code", None)
    if (
        # The connection closed before the client could write the request to it.
        isinstance(error, anyio.ClosedResourceError | anyio.BrokenResourceError)
        # The server refused the session and not the call.
        or code == _SESSION_ENDED
        or type(error).__name__ == "SessionNotFoundError"
    ):
        call.not_sent(error)
    elif code is None or code in _NO_ANSWER:
        call.lost_answer(f"The answer is lost: {type(error).__name__}: {text_of(error)}", error)
    else:
        call.refused(f"{text_of(error)} (JSON-RPC error {code})", error)


def _error(call: Call, reason: str) -> Exception:
    """Return the error of the MCP client again that the call ended with."""
    import mcp

    found = _RPC_ERROR.fullmatch(reason)
    if found is None:
        return ResultNotRecordedError(call.step, reason)
    message, code = found[1], int(found[2])
    error: Exception
    if hasattr(mcp, "MCPError"):
        error = mcp.MCPError(code=code, message=message)
    else:
        types: Any = mcp.types
        error = getattr(mcp, "McpError")(types.ErrorData(code=code, message=message))
    return error
