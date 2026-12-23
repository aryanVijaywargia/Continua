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
from collections.abc import Iterator
from datetime import timedelta
from typing import Any, NoReturn, TypeVar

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
_NEEDS = {
    "anthropic": "version 0.51 or later of the package anthropic",
    "openai": "version 1.78 or later of the package openai",
}
_PATHS = {
    "anthropic": re.compile(r"/(messages|complete)$"),
    "openai": re.compile(r"/(chat/completions|completions|responses)$"),
}
_WITHOUT = "To ask the model without the journal, use the client from before wrap."
_MAX_VALUE = 8 << 20  # the largest value that the journal stores
_MAX_PROBLEM = 1000  # characters of an answer that is an error
# The headers that have no secret, and how long the value of another one is at least.
_NO_SECRET = re.compile(r"accept|connection$|content-|host$|user-agent$|x-stainless-", re.I)
_MIN_SECRET = 6

_BLANK_LINE = re.compile(rb"(?:\r\n|\n|\r(?!\n)){2}")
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
    # Not with copy(), which loses some options in some versions. The parts that the client made
    # when they were first used, such as client.messages, belong to the original.
    wrapped.__dict__ = {
        name: value
        for name, value in original.__dict__.items()
        if not isinstance(getattr(kind, name, None), functools.cached_property)
    }
    if any(getattr(value, "_client", None) is original for value in wrapped.__dict__.values()):
        # An older version makes client.messages at once, and it would not use the journal.
        raise TypeError(
            f"continua.wrap needs {_NEEDS[provider]}. A part of this client holds the client "
            "itself, so its requests would not be recorded"
        )
    state: Any = wrapped
    state._client = journaled
    if hasattr(state, "_middleware_chain"):  # it belongs to the original too
        state._middleware_chain = state._build_middleware_chain()
    return wrapped


class _Journaled:
    """Marks a wrapped client."""


class _Stop(BaseException):
    """Carries an error of the journal through the client, which retries on each Exception."""

    def __init__(self, error: ContinuaError) -> None:
        super().__init__(error)
        self.error = error


def _raise(error: BaseException) -> NoReturn:
    """Raise what the program gets for an error of the client."""
    stops: list[_Stop] = []

    def only_stops(error: BaseException) -> bool:
        if isinstance(error, _Stop):
            stops.append(error)
            return True
        # A group of a task group, for example of a middleware. Python 3.10 has no class for it.
        errors = getattr(error, "exceptions", ())
        return bool(errors) and all(map(only_stops, errors))

    if not only_stops(error):
        raise error
    raise stops[0].error from stops[0].error.__cause__


@functools.cache
def _client_type(base: type[Any]) -> type[Any]:
    """Return the type of a wrapped client."""
    import inspect

    class JournaledCopies(_Journaled, base):  # type: ignore[misc]
        # With a client of the plain type, because some options get lost in another type.
        def copy(self, *args: Any, **kwargs: Any) -> Any:
            return wrap(self._plain().copy(*args, **kwargs))

        def with_options(self, *args: Any, **kwargs: Any) -> Any:
            return wrap(self._plain().with_options(*args, **kwargs))

        def _plain(self) -> Any:
            plain = object.__new__(base)
            plain.__dict__ = {**self.__dict__, "_client": self._client._original}
            return plain

    if inspect.iscoroutinefunction(base.request):

        class JournaledAsyncClient(JournaledCopies):
            async def request(self, *args: Any, **kwargs: Any) -> Any:
                try:
                    return await super().request(*args, **kwargs)
                except BaseException as error:
                    _raise(error)

        return JournaledAsyncClient

    class JournaledClient(JournaledCopies):
        def request(self, *args: Any, **kwargs: Any) -> Any:
            try:
                return super().request(*args, **kwargs)
            except BaseException as error:
                _raise(error)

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
                    for part in answer.split(chunk):
                        # Before the program gets the end: it can stop to read then.
                        if answer.is_at_end:
                            drive(answer.end_stream())
                        yield from answer.ready(part)
                rest = answer.rest()
                drive(answer.end_stream())
                yield from answer.ready(rest, last=True)
            except Exception as error:
                failure = error
            else:
                return
            has_all = answer.has_all(failure)
            if has_all:
                drive(answer.end_stream())
            # Without the end of the answer when the journal does not have it.
            if not isinstance(failure, ContinuaError):
                yield from answer.ready(last=True)
            if not has_all:
                raise drive(answer.failed(failure)) from failure.__cause__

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
                    for part in answer.split(chunk):
                        if answer.is_at_end:
                            await drive(answer.end_stream())
                        for event in answer.ready(part):
                            yield event
                rest = answer.rest()
                await drive(answer.end_stream())
                for event in answer.ready(rest, last=True):
                    yield event
            except Exception as error:
                failure = error
            else:
                return
            has_all = answer.has_all(failure)
            if has_all:
                await drive(answer.end_stream())
            # Without the end of the answer when the journal does not have it.
            if not isinstance(failure, ContinuaError):
                for event in answer.ready(last=True):
                    yield event
            if not has_all:
                raise (await drive(answer.failed(failure))) from failure.__cause__

        async def aclose(self) -> None:
            await self._response.aclose()
            self._answer.close_stream()

    class JournaledHTTP(base):  # type: ignore[misc]
        # Not in the state that it has in common with the original.
        __slots__ = ("_original",)

        # A property, so that a send in the state of the original does not take its place. The
        # original uses that one.
        @property
        def send(self) -> Any:
            return self._send

        def _send(self, request: Any, **options: Any) -> Any:
            call = _start(provider, request)
            if call is None:
                return self._original.send(request, **options)
            answer = _Answer(call, request, library)
            drive = call.owner.journal.drive
            try:
                response = drive(answer.begin())
                if response is None:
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

        # A property, so that a send in the state of the original does not take its place. The
        # original uses that one.
        @property
        def send(self) -> Any:
            return self._send

        async def _send(self, request: Any, **options: Any) -> Any:
            call = _start(provider, request)
            if call is None:
                return await self._original.send(request, **options)
            answer = _Answer(call, request, library)
            drive = call.owner.journal.adrive
            try:
                response = await drive(answer.begin())
                if response is None:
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
        body = json.loads(request.content)
        self._streams = body.get("stream") is True
        # A chat can ask for more than one answer. Which of them started, and which ended.
        prompts = body.get("prompt")  # of the older completions of OpenAI: one, or a list
        several = isinstance(prompts, list) and prompts and not isinstance(prompts[0], int)
        choices = body["n"] if isinstance(body.get("n"), int) else 1
        choices *= len(prompts) if several else 1
        self._started_choices = set(range(choices))
        self._ended_choices: set[Any] = set()
        self._is_recorded = False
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
        # Whether a choice went on after its end, and the events that wait for the end of all.
        self._goes_on = False
        self._held: list[bytes] = []

    def begin(self) -> Flow[Any]:
        """Return the recorded answer as a response, or None when the model has to answer."""
        answer = yield from self.call.begin()
        if isinstance(answer, Recorded):
            self._is_recorded = True
            return self._revive(answer.value)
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
        return self._streams and bool(response.is_success)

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
        if self._is_recorded:
            self.call.close()
            return
        value = None
        if response.is_success:
            try:
                value = json.loads(response.content)
                problem = _unfit(value, "the answer")
            except ValueError:
                problem = "The answer is not JSON"
            if isinstance(value, dict) and (
                value.get("error") or value.get("status") in ("failed", "cancelled")
            ):
                problem = json.dumps(value.get("error") or value)
        else:
            problem = f"HTTP {response.status_code}: {response.text}"
        yield from self._record(value, problem)

    def split(self, chunk: bytes) -> Iterator[bytes]:
        """Return the events that end in a part of a stream.

        The program gets one event at a time, for a new answer as for a recorded one. So how far
        it reads does not depend on how the answer comes, and is the same in a resume.
        """
        self._rest += chunk
        while end := _BLANK_LINE.search(self._rest, self._from):
            event = bytes(self._rest[: end.end()])
            del self._rest[: end.end()]
            self._from = 0
            if not self._ended:
                self._take(event)
            yield event
        self._from = max(0, len(self._rest) - 3)

    def ready(self, part: bytes = b"", last: bool = False) -> list[bytes]:
        """Return the events that the program gets now.

        A program can stop to read at the event that says why the model stopped, and leave the
        stream open. So this event waits for the end, which comes right after it. Then the answer
        is in the journal before the program goes on.
        """
        self._held.append(part)
        if self._complete and not self._ended and not last:
            return []
        ready, self._held = self._held, []
        return ready

    def has_all(self, error: Exception) -> bool:
        """Whether the connection broke after the answer. A recorded answer has no such error."""
        is_whole = self._complete and self._problem is None and not self._goes_on
        return is_whole and not isinstance(error, ContinuaError)

    def rest(self) -> bytes:
        """Return what came after the last event."""
        rest = bytes(self._rest)
        if not self._ended and rest.strip():
            # The end can be in it, but the clients do not read an event without a blank line.
            before = len(self._events)
            self._take(rest)
            del self._events[before:]
        return rest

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
                if not isinstance(choice, dict):
                    continue
                index = choice.get("index", 0)
                self._started_choices.add(index)
                self._goes_on |= index in self._ended_choices
                if choice.get("finish_reason"):
                    self._ended_choices.add(index)
            delta = data.get("delta")
            if event == "message_delta" and isinstance(delta, dict) and delta.get("stop_reason"):
                self._ended_choices |= self._started_choices
            # The number of tokens can come after it. Some servers send no other end.
            self._complete = self._ended_choices >= self._started_choices
            # The last event of the older completions of Anthropic.
            self._ended = event == "completion" and bool(data.get("stop_reason"))
            self._complete |= self._ended
        if event in _ERROR_EVENTS or isinstance(data, dict) and data.get("error"):
            self._problem = json.dumps(data)
            self._ended = True
        elif event in _LAST_EVENTS or data == "[DONE]":
            self._complete = self._ended = True

    @property
    def is_at_end(self) -> bool:
        """Whether the last event is there, and not recorded yet."""
        return self._ended and not self.call.over

    def end_stream(self) -> Flow[None]:
        """Record a stream that was read to its end."""
        if self.call.over:
            return
        if self._is_recorded:
            self.call.close()
            return
        yield from self._record(*self._stream())

    def _stream(self) -> tuple[Any, str | None]:
        value = {"events": self._events}
        problem = self._problem or _unfit(value, "the answer")
        if not self._complete and problem is None:
            problem = "The stream ended before the answer was complete"
        return value, problem

    def close_stream(self) -> None:
        """Account for a stream that the program does not read any more."""
        if not self.call.over:
            value, problem = self._stream()
            if problem is not None or self._held:
                self.call.close(ContinuaError("The stream was not read to its end"))
            elif self._is_recorded:
                self.call.close()
            else:  # the program has the answer, and not what comes after it
                self.call.returned(value)
                self.call.close(later=True)
        self._events, self._rest = [], bytearray()
        self._relayed.elapsed = timedelta(seconds=time.monotonic() - self._started)

    def _record(self, value: Any, problem: str | None) -> Flow[None]:
        if self.call.over:
            return  # the block ended before the answer
        if problem is None:
            self.call.returned(value)
        else:
            self.call.refused(self._without_secrets(problem))
        yield from self.call.settle()
        self.call.close()

    def _without_secrets(self, text: str) -> str:
        """Remove the values of the headers. An error can say which value was wrong."""
        secrets = {
            form
            for name, value in self._request.headers.items()
            if not _NO_SECRET.match(name)
            for part in value.split()
            if len(part) >= _MIN_SECRET
            for form in (part, repr(part)[1:-1], repr(part.encode())[2:-1], json.dumps(part)[1:-1])
        }
        for secret in sorted(secrets, key=len, reverse=True):  # one can be the start of another
            text = text.replace(secret, "***")
        return text[:_MAX_PROBLEM]

    def failed(self, error: Exception) -> Flow[Exception]:
        """Record an error, and return the one that the program gets."""
        if not self.call.over and not isinstance(error, ContinuaError):
            text = self._without_secrets(f"{type(error).__name__}: {text_of(error)}")
            self.call.refused(text, error)
            try:
                yield from self.call.settle()
            except Exception as raised:
                error = raised  # the same one, unless the journal is away
        self.call.close(error)
        return error


def _event_text(event: dict[str, Any]) -> str:
    data = event["data"]
    lines = _LINE_END.split(data) if isinstance(data, str) else [json.dumps(data)]
    name = "" if event.get("event") is None else f"event: {event['event']}\n"
    return name + "".join(f"data: {line}\n" for line in lines) + "\n"
