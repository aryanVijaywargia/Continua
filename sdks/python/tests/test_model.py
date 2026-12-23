"""Tests of continua.wrap against the scripted journal of tests/test_run.py, with the real clients
of Anthropic and OpenAI. tests/test_model_e2e.py has the tests with the real server.
"""

from __future__ import annotations

import asyncio
import gc
import json
from typing import Any

import anthropic
import httpx
import openai
import pytest

import continua
from continua import _model
from tests.model_server import Model, anthropic_events, chat_events, sse
from tests.test_run import FakeJournal, journal

__all__ = ["journal"]  # a fixture

MESSAGES: list[Any] = [{"role": "user", "content": "Hello"}]
KINDS = ["Anthropic", "AsyncAnthropic", "OpenAI", "AsyncOpenAI"]
WAYS = ["messages", "messages stream", "messages.stream", "chat", "chat stream", "responses"]
WAYS += ["responses stream"]


@pytest.fixture
def model() -> Model:
    return Model()


def crash() -> None:
    raise RuntimeError("crash")


async def ask(client: Any, way: str = "", hello: str = "Hello") -> str:
    """Ask in one of the ways of the client, and return the text of the answer."""
    is_async = isinstance(client, anthropic.AsyncAnthropic | openai.AsyncOpenAI)
    messages: Any = [{"role": "user", "content": hello}]
    way = way or ("messages" if hasattr(client, "messages") else "chat")

    async def get(value: Any) -> Any:
        return await value if is_async else value

    async def every(stream: Any) -> list[Any]:
        return [item async for item in stream] if is_async else list(stream)

    if way == "messages.stream":
        manager = client.messages.stream(model="m", max_tokens=9, messages=messages)
        if is_async:
            async with manager as stream:
                return str(await stream.get_final_text())
        with manager as stream:
            return str(stream.get_final_text())
    if way.startswith("messages"):
        options: Any = {"model": "m", "max_tokens": 9, "messages": messages}
        if way == "messages":
            return str((await get(client.messages.create(**options))).content[0].text)
        events = await every(await get(client.messages.create(**options, stream=True)))
        assert events[-1].type == "message_stop"
        return "".join(e.delta.text for e in events if e.type == "content_block_delta")
    if way.startswith("chat"):
        create = client.chat.completions.create
        if way == "chat":
            answer = await get(create(model="m", messages=messages))
            return str(answer.choices[0].message.content)
        chunks = await every(await get(create(model="m", messages=messages, stream=True)))
        return "".join(chunk.choices[0].delta.content or "" for chunk in chunks)
    if way == "responses":
        return str((await get(client.responses.create(model="m", input=hello))).output_text)
    events = await every(await get(client.responses.create(model="m", input=hello, stream=True)))
    return str(events[-1].response.output_text)


def ways_of(kind: str) -> list[str]:
    return [way for way in WAYS if way.startswith("messages") == ("Anthropic" in kind)]


@pytest.mark.parametrize(("kind", "way"), [(k, w) for k in KINDS for w in ways_of(k)])
async def test_a_recorded_answer(journal: FakeJournal, model: Model, kind: str, way: str) -> None:
    client = continua.wrap(model.client(kind))
    with pytest.raises(RuntimeError, match="crash"):
        async with continua.run("agent", key="k"):
            assert await ask(client, way) == "answer 1"
            assert await ask(client, way) == "answer 2"
            crash()
    async with continua.run("agent", key="k"):
        assert await ask(client, way) == "answer 1"
        assert await ask(client, way) == "answer 2"
        assert await ask(client, way) == "answer 3"
        assert await ask(client, way, "Other") == "answer 4"
    assert len(model.requests) == 4
    begin = journal.paths("calls:begin")[0]
    assert (begin["kind"], begin["effect_hint"]) == ("model", "read")
    assert begin["server"] == ("anthropic" if "Anthropic" in kind else "openai")
    assert begin["tool"] == {"m": "messages", "c": "chat/completions", "r": "responses"}[way[0]]
    assert begin["args"] == model.requests[0]
    assert "step_name" not in begin


async def test_a_wrapped_client_is_one_of_its_type(journal: FakeJournal, model: Model) -> None:
    client = model.client("Anthropic", max_retries=7, default_headers={"x-a": "b"})
    wrapped = continua.wrap(client)
    assert isinstance(wrapped, anthropic.Anthropic)
    assert wrapped.max_retries == 7
    assert wrapped.default_headers["x-a"] == "b"
    with continua.run("agent", key="k"):
        assert await ask(client) == "answer 1"
        assert journal.steps == [], "the first client is not recorded"
        assert await ask(wrapped.with_options(timeout=5)) == "answer 2"
        assert len(journal.steps) == 1
    assert await ask(wrapped) == "answer 3", "there is no run"
    wrapped.close()
    assert client.is_closed()


async def test_the_connections_outlive_the_first_client(journal: FakeJournal, model: Model) -> None:
    wrapped = continua.wrap(model.client("OpenAI"))
    gc.collect()
    assert await ask(wrapped) == "answer 1"
    default = continua.wrap(openai.OpenAI(api_key="k"))
    gc.collect()
    assert not default.is_closed()


def test_clients_that_wrap_does_not_take(model: Model) -> None:
    with pytest.raises(TypeError, match="Anthropic, AsyncAnthropic, OpenAI, AsyncOpenAI, not"):
        continua.wrap(object())
    with pytest.raises(TypeError, match="wrapped already"):
        continua.wrap(continua.wrap(model.client("OpenAI")))


async def test_other_requests_are_not_recorded(journal: FakeJournal, model: Model) -> None:
    client = continua.wrap(model.client("OpenAI"))
    with continua.run("agent", key="k"):
        client.embeddings.create(model="m", input="text", encoding_format="float")
    assert len(model.requests) == 1
    assert journal.steps == []


async def test_a_nested_model_call(journal: FakeJournal, model: Model) -> None:
    client = continua.wrap(model.client("AsyncAnthropic"))

    @continua.tool(effect="read")
    async def summarize() -> str:
        return await ask(client)

    async with continua.run("agent", key="k"):
        assert await summarize() == "answer 1"
    assert journal.steps[1]["step_name"].startswith("summarize#1 > anthropic/messages:")


@pytest.mark.parametrize("kind", KINDS)
@pytest.mark.parametrize("fault", ["status", "connection", "stream error", "cut stream"])
async def test_a_failed_answer_is_asked_for_again(
    journal: FakeJournal, model: Model, kind: str, fault: str
) -> None:
    """In the same pass, by the client or by the program, and in a later one."""
    streams = "stream" in fault
    openai_kind = "OpenAI" in kind
    way = ("chat" if openai_kind else "messages") + (" stream" if streams else "")
    error = {"type": "error", "error": {"type": "overloaded_error", "message": "busy"}}

    def fail(number: int, library: Any) -> Any:
        if number > 2:
            return None
        if fault == "status":
            return library.Response(529, json=error, headers={"retry-after-ms": "1"})
        if fault == "connection":
            raise library.ConnectError("refused")
        events = chat_events("Hi you") if openai_kind else anthropic_events("Hi you")
        events = events[:2]
        if fault == "stream error":
            events.append(("error", error))
        return library.Response(200, content=sse(events))

    model.instead = fail
    client = continua.wrap(model.client(kind, max_retries=0))
    expected: Any = (openai.APIError, anthropic.APIError)
    with pytest.raises(RuntimeError, match="crash"):
        async with continua.run("agent", key="k"):
            if fault == "cut stream":
                with pytest.raises(AssertionError) if not openai_kind else _nothing():
                    await ask(client, way)
            else:
                with pytest.raises(expected):
                    await ask(client, way)
            crash()
    client = continua.wrap(model.client(kind, max_retries=2))
    async with continua.run("agent", key="k"):
        if streams:  # the client does not repeat a stream that broke
            with pytest.raises(BaseException) if fault != "cut stream" else _nothing():  # noqa: B017
                await ask(client, way if openai_kind else "messages.stream")
        text = await ask(client, way)
    assert text == "answer 3"
    assert [step["status"] for step in journal.steps] == ["failed", "failed", "completed"]
    assert {step["occurrence"] for step in journal.steps} == {1}


def _nothing() -> Any:
    import contextlib

    return contextlib.nullcontext()


@pytest.mark.parametrize("kind", KINDS)
async def test_a_stream_that_the_program_leaves(
    journal: FakeJournal, model: Model, kind: str
) -> None:
    client = continua.wrap(model.client(kind))

    async def leave() -> None:
        options: Any = {"model": "m", "messages": MESSAGES, "stream": True}
        if "OpenAI" in kind:
            stream = client.chat.completions.create(**options)
        else:
            stream = client.messages.create(**options, max_tokens=9)
        if "Async" in kind:
            async with await stream as events:
                async for _ in events:
                    break
        else:
            with stream as events:
                for _ in events:
                    break

    async with continua.run("agent", key="k"):
        await leave()
        await ask(client, "chat stream" if "OpenAI" in kind else "messages stream")
    assert [step["status"] for step in journal.steps] == ["abandoned", "completed"]
    assert {step["occurrence"] for step in journal.steps} == {1}


async def test_a_stream_that_is_open_when_the_block_ends(
    journal: FakeJournal, model: Model
) -> None:
    client = continua.wrap(model.client("OpenAI"))
    with continua.run("agent", key="k"):
        stream = client.chat.completions.create(model="m", messages=MESSAGES, stream=True)
        next(stream)
    assert [step["status"] for step in journal.steps] == ["abandoned"]
    assert journal.status == "completed"
    assert len(list(stream)) == 2, "the program can read on, without the journal"
    assert [step["status"] for step in journal.steps] == ["abandoned"]


async def test_equal_requests_at_the_same_time(journal: FakeJournal, model: Model) -> None:
    client = continua.wrap(model.client("AsyncOpenAI"))
    with pytest.raises(RuntimeError, match="crash"):
        async with continua.run("agent", key="k"):
            first = await asyncio.gather(ask(client), ask(client), ask(client))
            crash()
    async with continua.run("agent", key="k"):
        assert sorted(await asyncio.gather(ask(client), ask(client), ask(client))) == sorted(first)
    assert len(model.requests) == 3


@pytest.mark.parametrize("kind", KINDS)
async def test_an_error_of_the_journal_is_not_tried_again(
    journal: FakeJournal, model: Model, kind: str
) -> None:
    """The clients repeat a request after each Exception, and hide the reason."""
    client = continua.wrap(model.client(kind, max_retries=5))
    denied = {"action": "deny", "reason": "No.", "seq": 1, "step_key": "x#1"}
    async with continua.run("agent", key="k"):
        journal.before = lambda path: (
            httpx.Response(200, json=denied) if path.endswith("begin") else None
        )
        with pytest.raises(continua.CallDeniedError, match="No\\."):
            await ask(client)
        journal.before = lambda path: None
    assert model.requests == []


async def test_a_cancelled_request(journal: FakeJournal, model: Model) -> None:
    client = continua.wrap(model.client("AsyncAnthropic"))

    def cancel(number: int, library: Any) -> None:
        if number == 1:
            raise asyncio.CancelledError

    model.instead = cancel
    async with continua.run("agent", key="k"):
        with pytest.raises(asyncio.CancelledError):
            await ask(client)
        assert await ask(client) == "answer 2"
    assert [step["status"] for step in journal.steps] == ["abandoned", "completed"]


async def test_a_request_that_is_too_large(
    journal: FakeJournal, model: Model, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(_model, "_MAX_VALUE", 300)
    client = continua.wrap(model.client("Anthropic"))
    with continua.run("agent", key="k"):
        assert await ask(client, hello="a" * 300) == "answer 1"
        assert journal.steps == []
        monkeypatch.setattr(_model, "_MAX_VALUE", 100)
        assert await ask(client) == "answer 2"
    assert [step["status"] for step in journal.steps] == ["failed"]


@pytest.mark.parametrize("line_end", ["\n", "\r\n", "\r", "\n\r\n"])
@pytest.mark.parametrize("size", [1, 2, 3, 7, 1000])
def test_the_parts_of_a_stream_can_have_each_size(line_end: str, size: int) -> None:
    class Request:
        content = b'{"stream": true}'

    def split(body: bytes, size: int) -> tuple[Any, list[bytes]]:
        call: Any = None
        answer = _model._Answer(call, Request, None)
        parts = [body[i : i + size] for i in range(0, len(body), size)]
        return answer, [event for part in parts for event in answer.split(part)]

    events = [(None, "a\nb"), *anthropic_events("H\u00e4llo \u2028 you")]
    body = b": hello\n\n" + sse(events).replace(b"data: a\nb", b"data: a\ndata: b")
    if line_end == "\n\r\n":  # a server that mixes them
        body = body.replace(b"\n\n", b"\n\r\n")
    else:
        body = body.replace(b"\n", line_end.encode())
    answer, parts = split(body, size)
    assert (b"".join(parts) + answer.rest()).strip() == body.strip()
    assert [(e["event"], e["data"]) for e in answer._events] == events
    assert answer._ended and answer._complete
    revived = "".join(_model._event_text(event) for event in answer._events)
    assert "\u2028" not in revived, "httpx takes it for the end of a line"
    assert split(revived.encode(), 1000)[0]._events == answer._events


@pytest.mark.parametrize("kind", ["OpenAI", "AsyncOpenAI"])
async def test_a_resume_leaves_a_stream_where_the_first_pass_did(
    journal: FakeJournal, model: Model, kind: str
) -> None:
    """Then the next equal request gets the answer that it got before."""
    client = continua.wrap(model.client(kind))

    async def agent() -> list[str]:
        async with continua.run("agent", key="k"):
            stream = client.chat.completions.create(model="m", messages=MESSAGES, stream=True)
            if kind == "OpenAI":
                next(stream)
                stream.close()
            else:
                stream = await stream
                await anext(stream)
                await stream.close()
            found.append(await ask(client, "chat stream"))
            raise RuntimeError("crash")

    found: list[str] = []
    for _ in range(3):
        with pytest.raises(RuntimeError, match="crash"):
            await agent()
    assert found == ["answer 2"] * 3
    assert len(model.requests) == 2


@pytest.mark.parametrize("way", ["closed", "open", "broken", "ping", "short"])
@pytest.mark.parametrize("kind", KINDS)
async def test_a_program_that_leaves_a_stream_at_the_finish(
    journal: FakeJournal, model: Model, kind: str, way: str
) -> None:
    """It has the whole answer then, and the journal has it before the program goes on."""
    is_openai = "OpenAI" in kind

    def instead(number: int, library: Any) -> Any:
        events = (chat_events if is_openai else anthropic_events)("all")
        if way == "ping":
            events[-1:-1] = [("ping", {"type": "ping"})]
        else:
            del events[-1]

        class Body(library.SyncByteStream, library.AsyncByteStream):  # type: ignore[misc]
            def __iter__(self) -> Any:
                yield from (sse([event]) for event in events)
                if way == "broken":
                    raise library.ReadError("reset")

            async def __aiter__(self) -> Any:
                for part in self:
                    yield part

        return library.Response(200, stream=Body())

    if way in ("broken", "ping", "short"):
        model.instead = instead
    client = continua.wrap(model.client(kind))
    ask: Any = client.chat.completions if is_openai else client.messages
    options: Any = {} if is_openai else {"max_tokens": 9}

    def is_last(event: Any) -> bool:
        if is_openai:
            return bool(event.choices[0].finish_reason)
        return event.type == "message_delta"

    for _ in range(2):
        with pytest.raises(RuntimeError, match="crash"):
            async with continua.run("agent", key="k"):
                stream = ask.create(model="m", messages=MESSAGES, stream=True, **options)
                if kind.startswith("Async"):
                    stream = await stream
                    async for event in stream:
                        if is_last(event):
                            break
                else:
                    for event in stream:
                        if is_last(event):
                            break
                assert [step["status"] for step in journal.steps] == ["completed"]
                if way == "closed":
                    await stream.close() if kind.startswith("Async") else stream.close()
                crash()
        assert [step["status"] for step in journal.steps] == ["completed"]
    assert len(model.requests) == 1


@pytest.mark.parametrize("kind", ["OpenAI", "AsyncOpenAI"])
async def test_the_finish_does_not_come_without_the_journal(
    journal: FakeJournal, model: Model, kind: str
) -> None:
    """The program could act on an answer that a resume would not give it."""
    client = continua.wrap(model.client(kind))
    texts = []
    with pytest.raises(continua.ContinuaError):
        async with continua.run("agent", key="k"):
            journal.before = lambda path: (
                httpx.Response(403, json={"error": "No."}) if path.endswith("complete") else None
            )
            stream = client.chat.completions.create(model="m", messages=MESSAGES, stream=True)
            if kind == "OpenAI":
                for chunk in stream:
                    texts.append(chunk.choices[0].finish_reason)
            else:
                async for chunk in await stream:
                    texts.append(chunk.choices[0].finish_reason)
    assert texts == [None, None]


@pytest.mark.parametrize("way", ["error", "failed", "half"])
async def test_a_bad_answer_with_a_good_status(
    journal: FakeJournal, model: Model, way: str
) -> None:
    half = [*chat_events("Hi you")[:2], chat_events("")[2]]
    half.append((None, {**half[0][1], "choices": [{"index": 1, "delta": {"content": "a"}}]}))
    answers = {
        "error": lambda library: library.Response(200, json={"error": {"message": "busy"}}),
        "failed": lambda library: library.Response(200, json={"id": "r", "status": "failed"}),
        "half": lambda library: library.Response(200, content=sse(half)),
    }
    model.instead = lambda number, library: answers[way](library) if number == 1 else None
    client = continua.wrap(model.client("OpenAI"))
    with continua.run("agent", key="k"):
        for _ in range(2):
            if way == "error":
                client.chat.completions.create(model="m", messages=MESSAGES)
            elif way == "failed":
                client.responses.create(model="m", input="Hello")
            else:
                list(client.chat.completions.create(model="m", messages=MESSAGES, stream=True))
    assert [step["status"] for step in journal.steps] == ["failed", "completed"]


@pytest.mark.parametrize("kind", KINDS)
async def test_no_secret_goes_to_the_journal(journal: FakeJournal, model: Model, kind: str) -> None:
    def fail(number: int, library: Any) -> Any:
        if number == 1:
            raise library.LocalProtocolError("Illegal header value b'Bearer sk-secret\\n'")
        return library.Response(401, json={"error": {"message": "The key sk-secret is wrong"}})

    model.instead = fail
    client = continua.wrap(model.client(kind, max_retries=0).with_options(api_key="sk-secret"))
    errors: Any = (openai.APIError, anthropic.APIError)
    async with continua.run("agent", key="k"):
        for _ in range(2):
            with pytest.raises(errors):
                await ask(client)
    assert len(journal.steps) == 2
    assert "Illegal header value" in journal.steps[0]["error"]
    assert "HTTP 401" in journal.steps[1]["error"]
    assert "sk-secret" not in json.dumps(journal.requests)


@pytest.mark.parametrize("key", ['sk-"secret', "sk-top\x00secret", "team-a-secret"])
def test_a_secret_in_another_form(journal: FakeJournal, model: Model, key: str) -> None:
    forms = [json.dumps(key), repr(key.encode()), key]

    def fail(number: int, library: Any) -> Any:
        return library.Response(401, text=f"The key {forms[number - 1]} is wrong")

    model.instead = fail
    options: Any = {"max_retries": 0, "default_headers": {"x-team": "team-a"}}
    client = continua.wrap(model.client("OpenAI", **options).with_options(api_key=key))
    with continua.run("agent", key="k"):
        for _ in forms:
            with pytest.raises(openai.APIError):
                client.chat.completions.create(model="m", messages=MESSAGES)
    assert len(journal.steps) == 3
    assert "secret" not in json.dumps(journal.requests)


@pytest.mark.parametrize("kind", KINDS)
async def test_a_copy_with_other_connections(journal: FakeJournal, model: Model, kind: str) -> None:
    other = model.client(kind)._client
    client = continua.wrap(model.client(kind))
    copies = [client.with_options(http_client=other), client.copy(timeout=3)]
    async with continua.run("agent", key="k"):
        for copy in copies:
            assert isinstance(copy, _model._Journaled)
            await ask(copy)
    assert len(journal.steps) == 2


def test_an_older_version_of_a_client(model: Model) -> None:
    """It makes the parts of the client at once."""

    class Part:
        _client: Any = None

    client = model.client("OpenAI")
    client.part = Part()
    client.part._client = client
    with pytest.raises(TypeError, match=r"needs version 1\.78 or later of the package openai"):
        continua.wrap(client)


async def test_a_group_of_errors_does_not_hide_the_error_of_the_journal(
    journal: FakeJournal, model: Model
) -> None:
    client = continua.wrap(model.client("AsyncAnthropic"))

    class Group(BaseException):
        exceptions: tuple[BaseException, ...] = ()

    group = Group()
    group.exceptions = (_model._Stop(continua.ContinuaError("away")),)
    with pytest.raises(continua.ContinuaError, match="away"):
        _model._raise(group)
    group.exceptions = (*group.exceptions, KeyboardInterrupt())
    with pytest.raises(Group):
        _model._raise(group)
    assert client is not None


async def test_the_options_of_an_azure_client(journal: FakeJournal, model: Model) -> None:
    options = {"azure_endpoint": "https://a.test", "azure_deployment": "d", "api_version": "v"}
    client = model.client("AzureOpenAI", **options)
    client.chat  # noqa: B018 - the wrapped client must not use this one
    paths = []

    def see(number: int, library: Any) -> None:
        paths.append(model.paths[-1])

    model.instead = see
    with continua.run("agent", key="k"):
        for asked in (client, continua.wrap(client)):
            asked.chat.completions.create(model="m", messages=MESSAGES)
            asked.responses.create(model="m", input="Hello")
    assert paths[:2] == paths[2:]
    assert len(journal.steps) == 2


async def test_a_send_that_a_user_replaced(journal: FakeJournal, model: Model) -> None:
    client = model.client("OpenAI")
    seen = []
    send = client._client.send

    def patched(request: Any, **options: Any) -> Any:
        seen.append(request)
        return send(request, **options)

    client._client.send = patched
    with continua.run("agent", key="k"):
        assert await ask(continua.wrap(client)) == "answer 1"
    assert len(seen) == len(journal.steps) == 1
