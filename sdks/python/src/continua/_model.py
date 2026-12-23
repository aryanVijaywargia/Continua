"""``continua.wrap``: the answers of a model are steps of the run around them.

The clients of Anthropic and OpenAI send each request through an httpx client. This one is
replaced, so each attempt of a client that retries is a call of its own, and everything that the
client makes of an answer, such as parsed objects and streams, works for a recorded one too.
"""

from __future__ import annotations

import functools
import json
import logging
import re
import sys
import time
from datetime import timedelta
from typing import Any, TypeVar

from ._journal import Flow, encode
from ._run import Call, Recorded, check_json, current_pass, text_of
from .exceptions import ContinuaError, ResultNotRecordedError

logger = logging.getLogger("continua")

T = TypeVar("T")

# The clients that wrap takes, and the end of the paths that ask a model. A compatible server can
# have another path before it.
_CLIENTS = {
    "anthropic": ("Anthropic", "AsyncAnthropic"),
    "openai": ("OpenAI", "AsyncOpenAI"),
}
_PATHS = {
    "anthropic": re.compile(r"/(messages|complete)$"),
    "openai": re.compile(r"/(chat/completions|completions|responses)$"),
}
_WITHOUT = "To ask the model without the journal, use the client from before wrap."
_MAX_VALUE = 8 << 20  # the largest value that the journal stores
_MAX_PROBLEM = 1000  # characters of an answer that is an error

_BLANK_LINE = re.compile(rb"\r\n\r\n|\n\n|\r\r")
_LINE_END = re.compile(r"\r\n|\n|\r")
_LAST_EVENTS = ("message_stop", "response.completed", "response.incomplete")
_ERROR_EVENTS = ("error", "response.failed")


def wrap(client: T) -> T:
    """Record the answers of a model as steps of the ``continua.run`` around them.

        client = continua.wrap(anthropic.Anthropic())
        with continua.run("agent", key="ticket-17"):
            client.messages.create(model=..., max_tokens=1024, messages=messages)

    A request that has a recorded answer returns it, and does not go to the model. So the program
    gets the same tool calls again. Outside of a run, the requests go to the model as they are. So
    do all others, such as embeddings and batches.

    Args:
        client: An ``Anthropic``, ``AsyncAnthropic``, ``OpenAI`` or ``AsyncOpenAI`` client, or one
            of a class that is based on them, such as ``AzureOpenAI``. It stays usable, and its own
            requests are not recorded

    Returns:
        A client of the same type on the same connections.
    """
    kind: Any = type(client)
    if issubclass(kind, _Journaled):
        raise TypeError("This client is wrapped already")
    for provider, names in _CLIENTS.items():
        module = sys.modules.get(provider)
        if module is not None and isinstance(client, tuple(getattr(module, n) for n in names)):
            break
    else:
        known = ", ".join(name for names in _CLIENTS.values() for name in names)
        raise TypeError(f"continua.wrap takes a client of {known}, not {kind.__name__}")
    original: Any = client
    http: Any = original._client
    base: Any = type(http)
    journaled = object.__new__(_http_type(base, provider))
    # One state for both, so the connections are the same, and closing one closes the other.
    journaled.__dict__ = http.__dict__
    journaled._original = http
    wrapped: T = object.__new__(_client_type(kind))
    wrapped.__dict__ = original.copy(http_client=journaled).__dict__
    return wrapped


class _Journaled:
    """Marks a wrapped client."""


class _Stop(BaseException):
    """Carries an error of the journal through the client, which retries on each Exception."""

    def __init__(self, error: ContinuaError) -> None:
        super().__init__(error)
        self.error = error


@functools.cache
def _client_type(base: type[Any]) -> type[Any]:
    """Return a type whose copies, such as those of ``with_options``, are wrapped too."""
    import inspect

    if inspect.iscoroutinefunction(base.request):

        class JournaledAsyncClient(_Journaled, base):  # type: ignore[misc]
            async def request(self, *args: Any, **kwargs: Any) -> Any:
                try:
                    return await super().request(*args, **kwargs)
                except _Stop as stop:
                    raise stop.error from stop.error.__cause__

        return JournaledAsyncClient

    class JournaledClient(_Journaled, base):  # type: ignore[misc]
        def request(self, *args: Any, **kwargs: Any) -> Any:
            try:
                return super().request(*args, **kwargs)
            except _Stop as stop:
                raise stop.error from stop.error.__cause__

    return JournaledClient


@functools.cache
def _http_type(base: type[Any], provider: str) -> type[Any]:
    # The newer versions of both packages use httpx2, a fork of httpx with the same classes.
    root = next(b for b in base.__mro__ if b.__module__.partition(".")[0] in ("httpx", "httpx2"))
    library: Any = sys.modules[root.__module__.partition(".")[0]]

    class Body(library.SyncByteStream):  # type: ignore[misc]
        def __init__(self, answer: _Answer, response: Any) -> None:
            self._answer, self._response = answer, response

        def __iter__(self) -> Any:
            answer = self._answer
            drive = answer.call.owner.journal.drive
            try:
                for chunk in self._response.iter_bytes():
                    if answer.feed(chunk):
                        # Before the program gets the end: it can stop to read then.
                        drive(answer.end_stream())
                    yield chunk
                drive(answer.end_stream())
            except Exception as error:
                raise drive(answer.failed(error)) from error.__cause__

        def close(self) -> None:
            self._response.close()
            self._answer.close_stream()

    class AsyncBody(library.AsyncByteStream):  # type: ignore[misc]
        def __init__(self, answer: _Answer, response: Any) -> None:
            self._answer, self._response = answer, response

        async def __aiter__(self) -> Any:
            answer = self._answer
            drive = answer.call.owner.journal.adrive
            try:
                async for chunk in self._response.aiter_bytes():
                    if answer.feed(chunk):
                        await drive(answer.end_stream())
                    yield chunk
                await drive(answer.end_stream())
            except Exception as error:
                raise (await drive(answer.failed(error))) from error.__cause__

        async def aclose(self) -> None:
            await self._response.aclose()
            self._answer.close_stream()

    class JournaledHTTP(base):  # type: ignore[misc]
        # Not in the state that it has in common with the original.
        __slots__ = ("_original",)

        def send(self, request: Any, **options: Any) -> Any:
            call = _start(provider, request)
            if call is None:
                return self._original.send(request, **options)
            answer = _Answer(call, request, library)
            drive = call.owner.journal.drive
            try:
                recorded = drive(answer.begin())
                if recorded is not None:
                    return recorded
                response = self._original.send(request, **{**options, "stream": True})
                if answer.is_stream(response):
                    return answer.relay(response, Body(answer, response))
                response.read()
                drive(answer.end(response))
                return response
            except Exception as error:
                raise _carried(drive(answer.failed(error))) from error.__cause__
            except BaseException as error:
                call.close(error)
                raise

        def __del__(self) -> None:
            pass  # the original closes the connections

    class JournaledAsyncHTTP(base):  # type: ignore[misc]
        __slots__ = ("_original",)

        async def send(self, request: Any, **options: Any) -> Any:
            call = _start(provider, request)
            if call is None:
                return await self._original.send(request, **options)
            answer = _Answer(call, request, library)
            drive = call.owner.journal.adrive
            try:
                recorded = await drive(answer.begin())
                if recorded is not None:
                    return recorded
                response = await self._original.send(request, **{**options, "stream": True})
                if answer.is_stream(response):
                    return answer.relay(response, AsyncBody(answer, response))
                await response.aread()
                await drive(answer.end(response))
                return response
            except Exception as error:
                raise _carried(await drive(answer.failed(error))) from error.__cause__
            except BaseException as error:
                call.close(error)
                raise

        def __del__(self) -> None:
            pass

    return JournaledAsyncHTTP if issubclass(base, library.AsyncClient) else JournaledHTTP


def _start(provider: str, request: Any) -> Call | None:
    """Count the call. Return None for a request that is not recorded."""
    path = _PATHS[provider].search(request.url.path)
    is_json = request.headers.get("content-type", "").startswith("application/json")
    if request.method != "POST" or path is None or not is_json:
        return None
    try:
        run = current_pass(f"{provider}/{path[1]}", _WITHOUT)
        if run is None:
            return None
        arguments = json.loads(request.content)
        problem = _unfit(arguments, "the request")
        if problem is not None:
            logger.warning("Continua: a request to a model is not recorded: %s", problem)
            return None
        return run.start_model(provider, path[1], arguments)
    except ContinuaError as error:
        raise _Stop(error) from error.__cause__


def _carried(error: Exception) -> BaseException:
    return _Stop(error) if isinstance(error, ContinuaError) else error


def _unfit(value: Any, where: str) -> str | None:
    """Return why the journal cannot keep the value."""
    try:
        check_json(value, where)
    except TypeError as error:
        return str(error)
    return f"{where} is over 8 MiB" if len(encode(value).encode()) > _MAX_VALUE else None


class _Answer:
    """The answer of a model to one request: a recorded one, or a new one that gets recorded.

    An answer that is an error, or that ended early, is recorded as a failed step. A failed call
    of a model runs again, in the same pass and in a later one.
    """

    def __init__(self, call: Call, request: Any, library: Any) -> None:
        self.call = call
        self._request = request
        self._library = library
        self._streams = json.loads(request.content).get("stream") is True
        self._relayed: Any = None
        self._started = time.monotonic()
        # What came of a stream after the last complete event, and where to look for its end.
        self._rest = bytearray()
        self._from = 0
        self._events: list[dict[str, Any]] = []
        self._problem: str | None = None
        # Whether the model has said everything, and whether the stream has ended too.
        self._complete = False
        self._ended = False

    def begin(self) -> Flow[Any]:
        """Return the recorded answer as a response, or None when the model has to answer."""
        answer = yield from self.call.begin()
        if isinstance(answer, Recorded):
            response = self._revive(answer.value)
            self.call.close()
            return response
        if self.call.over:
            raise ContinuaError(f"The block of the run ended. {self.call.step!r} did not run.")
        self.call.started = True
        return None

    def _revive(self, value: Any) -> Any:
        kind = "application/json"
        content = encode(value)
        if self._streams:
            kind = "text/event-stream"
            if not isinstance(value, dict) or not isinstance(value.get("events"), list):
                raise ResultNotRecordedError(
                    self.call.step, 'the result is no stream, which has the form {"events": [...]}'
                )
            content = "".join(_event_text(event) for event in value["events"])
        response = self._library.Response(
            200, headers={"content-type": kind}, content=content.encode(), request=self._request
        )
        response.elapsed = timedelta(0)
        return response

    def is_stream(self, response: Any) -> bool:
        return self._streams and response.is_success

    def relay(self, response: Any, body: Any) -> Any:
        """Return the response with a body that records what the program reads."""
        gone = ("content-encoding", "content-length", "transfer-encoding")  # the body is decoded
        headers = [(k, v) for k, v in response.headers.multi_items() if k.lower() not in gone]
        self._relayed = self._library.Response(
            response.status_code,
            headers=headers,
            stream=body,
            request=self._request,
            extensions=response.extensions,
        )
        return self._relayed

    def end(self, response: Any) -> Flow[None]:
        """Record an answer that came in one piece."""
        value = None
        if response.is_success:
            try:
                value = json.loads(response.content)
                problem = _unfit(value, "the answer")
            except ValueError:
                problem = "The answer is not JSON"
        else:
            problem = f"HTTP {response.status_code}: {response.text[:_MAX_PROBLEM]}"
        yield from self._record(value, problem)

    def feed(self, chunk: bytes) -> bool:
        """Take a part of a stream. Return True once, when the end is in it."""
        if self._ended:
            return False
        self._rest += chunk
        while not self._ended and (end := _BLANK_LINE.search(self._rest, self._from)):
            self._take(bytes(self._rest[: end.start()]))
            del self._rest[: end.end()]
            self._from = 0
        self._from = max(0, len(self._rest) - 3)
        return self._ended

    def _take(self, block: bytes) -> None:
        event, lines = None, []
        for line in _LINE_END.split(block.decode("utf-8", "replace")):
            name, _, value = line.partition(":")
            value = value.removeprefix(" ")
            if name == "event":
                event = value
            elif name == "data":
                lines.append(value)
        if event is None and not lines:
            return  # a comment, which keeps the connection open
        data: Any = "\n".join(lines)
        if data.startswith("{"):
            try:
                data = json.loads(data)
            except ValueError:
                pass
        self._events.append({"event": event, "data": data})
        if isinstance(data, dict):
            event = data.get("type") or event
            choices = data.get("choices")
            for choice in choices if isinstance(choices, list) else []:
                if isinstance(choice, dict) and choice.get("finish_reason"):
                    self._complete = True  # the tokens used can come after it
        if event in _ERROR_EVENTS or isinstance(data, dict) and data.get("error"):
            self._problem = json.dumps(data)[:_MAX_PROBLEM]
            self._ended = True
        elif event in _LAST_EVENTS or data == "[DONE]":
            self._complete = self._ended = True

    def end_stream(self) -> Flow[None]:
        """Record a stream that was read to its end."""
        if self.call.over:
            return
        if not self._ended and self._rest.strip():
            self._take(bytes(self._rest))
        self._ended = True
        value = {"events": self._events}
        problem = self._problem or _unfit(value, "the answer")
        if not self._complete and problem is None:
            problem = "The stream ended before the answer was complete"
        yield from self._record(value, problem)

    def close_stream(self) -> None:
        """Account for a stream that the program does not read any more."""
        self._ended = True
        self._events, self._rest = [], bytearray()
        self._relayed.elapsed = timedelta(seconds=time.monotonic() - self._started)
        if not self.call.over:
            self.call.close(ContinuaError("The stream was not read to its end"))

    def _record(self, value: Any, problem: str | None) -> Flow[None]:
        if self.call.over:
            return  # the block ended before the answer
        if problem is None:
            self.call.returned(value)
        else:
            logger.debug("Continua: %s failed: %s", self.call.step, problem)
            self.call.refused(problem)
        yield from self.call.settle()
        self.call.close()

    def failed(self, error: Exception) -> Flow[Exception]:
        """Record an error, and return the one that the program gets."""
        if not self.call.over and not isinstance(error, ContinuaError):
            self.call.refused(f"{type(error).__name__}: {text_of(error)}", error)
            try:
                yield from self.call.settle()
            except Exception as raised:
                error = raised  # the same one, unless the journal is away
        self.call.close(error)
        return error


def _event_text(event: dict[str, Any]) -> str:
    data = event["data"]
    lines = _LINE_END.split(data) if isinstance(data, str) else [encode(data)]
    name = "" if event.get("event") is None else f"event: {event['event']}\n"
    return name + "".join(f"data: {line}\n" for line in lines) + "\n"
