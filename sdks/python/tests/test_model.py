"""Tests of continua.wrap against the scripted journal of tests/test_run.py, with the real clients
of Anthropic and OpenAI. tests/test_model_e2e.py has the tests with the real server.
"""

from __future__ import annotations

import asyncio
import gc
import json
from typing import Any

import anthropic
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
    is_async = (
        "Async" in type(client).__mro__[2 if isinstance(client, _model._Journaled) else 0].__name__
    )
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
        import httpx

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


@pytest.mark.parametrize("line_end", ["\n", "\r\n", "\r"])
@pytest.mark.parametrize("size", [1, 2, 3, 7, 1000])
def test_the_parts_of_a_stream_can_have_each_size(line_end: str, size: int) -> None:
    class Request:
        content = b'{"stream": true}'

    events = [*anthropic_events("H\u00e4llo \u2028 you"), (None, "a\nb")]
    end = events.pop()
    body = b": hello\n\n" + sse([end, *events]).replace(b"data: a\nb", b"data: a\ndata: b")
    body = body.replace(b"\n", line_end.encode())
    call: Any = None
    answer = _model._Answer(call, Request, None)
    ended = [answer.feed(body[i : i + size]) for i in range(0, len(body), size)]
    assert ended.count(True) == 1
    assert ended[-1]
    assert [(e["event"], e["data"]) for e in answer._events] == [(None, "a\nb"), *events]
    revived = "".join(_model._event_text(event) for event in answer._events)
    again = _model._Answer(call, Request, None)
    again.feed(revived.encode())
    assert again._events == answer._events
    assert json.loads(json.dumps(answer._events)) == answer._events
