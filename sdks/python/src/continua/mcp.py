"""``continua.mcp.wrap``: the tool calls of an MCP client are steps of the run around them."""

from __future__ import annotations

import functools
import importlib
import json
import re
from typing import Any, TypeVar

from ._journal import check_json, text_of
from ._run import Call, Execute, Failed, Recorded, current_pass
from .exceptions import ResultNotRecordedError

T = TypeVar("T")

# The codes of the errors that the MCP client makes itself when no answer came, or none that it can
# read: the connection closed, the time was over (408 in mcp 1), an HTTP status such as 504, a body
# that is no JSON, or none at all. A server can use them too. Then a user decides without need,
# which is better than a write that runs twice.
_NO_ANSWER = (-32000, -32001, 408, -32603, -32700, -32600)
# The code of mcp 1 for an HTTP 404: the server does not know the session. It is positive by
# mistake, so no server sends it.
_SESSION_ENDED = 32600
# What mcp 2 says for an HTTP 404 without a session.
_NO_ADDRESS = (-32601, "Not Found")
_WITHOUT = "To call it without the journal, use the client from before wrap."
# How `continua mcp wrap` records a JSON-RPC error too.
_RPC_ERROR = re.compile(r"(.*) \(JSON-RPC error (-?\d+)\)", re.DOTALL)
# What the server puts before the error of an equal call that the program gave up.
_REPEATED = "This call did not run. This is the recorded error of an earlier equal call: "
# What `continua mcp wrap` puts before the result too.
_EDITED = "Continua: a person edited the arguments of this call before it ran."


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
        if hasattr(base, "experimental"):  # mcp 1

            @property
            def experimental(self) -> Any:
                # The one of the base is in the shared state, and belongs to one of the two clients.
                module: Any = importlib.import_module("mcp.client.experimental")
                return module.ExperimentalClientFeatures(self)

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
            arguments = sent.get("arguments") or {}
            check_json(arguments, f"the arguments of {tool!r}")
            call = run.start_mcp(server or _name_of(self), tool, arguments)
            with call:
                answer = await run.journal.adrive(call.begin())
                if isinstance(answer, Recorded):
                    recorded = _validate(result_type, answer.value)
                    return _noted(recorded) if answer.edited else recorded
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
                return result if answer.edited is None else _noted(result)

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


def _noted(result: Any) -> Any:
    """Return the tool result with a first line that a person edited the arguments.

    The model that made the call takes the result for one of its own arguments otherwise.
    """
    import mcp

    if not hasattr(result, "content"):
        return result
    note = mcp.types.TextContent(type="text", text=_EDITED)
    return result.model_copy(update={"content": [note, *result.content]})


def _validate(result_type: Any, value: Any) -> Any:
    import pydantic

    validate = getattr(result_type, "model_validate", None)
    if validate is None:
        validate = functools.partial(result_type.validate_python, by_name=False)  # a TypeAdapter
    try:
        return validate(value)
    except pydantic.ValidationError:
        # A user supplied this result at a gate, as a plain value.
        text = value if isinstance(value, str) else json.dumps(value, ensure_ascii=False)
        # A plain value is under this name in the structured result of a server of the package.
        structured = value if isinstance(value, dict) else {"result": value}
        content = [{"type": "text", "text": text}]
        return validate({"content": content, "structuredContent": structured})


def _record(call: Call, error: Exception) -> None:
    """Record a call that raised. The program gets the error as it is."""
    import anyio

    code = getattr(getattr(error, "error", None), "code", None)
    text = text_of(error)
    if (
        # The connection closed before the client could write the request to it.
        isinstance(error, anyio.ClosedResourceError | anyio.BrokenResourceError)
        # The client says so, and not the text of an answer: a tool that wrote something can answer
        # with the error of another server.
        or code == _SESSION_ENDED
        or type(error).__name__ == "SessionNotFoundError"
    ):
        call.not_sent(error)
    elif code is None or code in _NO_ANSWER or (code, text) == _NO_ADDRESS:
        call.lost_answer(f"The answer is lost: {type(error).__name__}: {text}", error)
    else:
        call.refused(f"{text} (JSON-RPC error {code})", error)


def _error(call: Call, reason: str) -> Exception:
    """Return the error of the MCP client again that the call ended with."""
    import mcp

    found = _RPC_ERROR.fullmatch(reason.removeprefix(_REPEATED))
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
