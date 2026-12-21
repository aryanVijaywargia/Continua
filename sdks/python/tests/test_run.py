"""Tests of continua.run and @continua.tool against a scripted journal, so CI runs them without
the `continua` binary. tests/test_run_e2e.py has the tests with the real server.
"""

from __future__ import annotations

import asyncio
import contextvars
import json
import logging
import os
import re
import threading
from collections.abc import Callable, Iterator
from typing import Any

import httpx
import pytest

import continua
from continua import _run

RUN_ID = "0193f6c2-7d1e-7c4a-9f0e-3b5d1a2c4e6f"


class FakeJournal:
    """Answers the requests of the SDK as the server does for one run without gates."""

    def __init__(self) -> None:
        self.steps: list[dict[str, Any]] = []
        self.attached: set[str] = set()
        self.requests: list[tuple[str, dict[str, Any]]] = []
        self.status = "open"
        # Each one gets a path, and can raise a TransportError before or after the server
        # handled the request, or return a response in place of the server.
        self.before: Callable[[str], httpx.Response | None] = lambda path: None
        self.after: Callable[[str], None] = lambda path: None

    def handle(self, request: httpx.Request) -> httpx.Response:
        path = request.url.path
        body = json.loads(request.content) if request.content else {}
        refused = self.before(path)
        if refused is not None:
            return refused
        self.requests.append((path, body))
        answer = self.answer(request.method, path, body)
        self.after(path)
        return httpx.Response(200, json=answer)

    def paths(self, end: str) -> list[dict[str, Any]]:
        return [body for path, body in self.requests if path.endswith(end)]

    def answer(self, method: str, path: str, body: dict[str, Any]) -> Any:
        run = {"id": RUN_ID, "trace_id": "t1", "status": self.status, "steps": self.steps}
        if path == "/v1/runs" or path == f"/v1/runs/{RUN_ID}":
            return run
        if path.endswith("/finish"):
            self.status = body["status"]
            return run
        if path.startswith("/v1/executors/"):
            executor_id = path.rsplit("/", 1)[1]
            kind = "shim" if executor_id == "shim" else "sdk"
            return {"attached": executor_id in self.attached, "kind": kind}
        if path.endswith("calls:begin"):
            return self.begin(body)
        ended = re.fullmatch(rf"/v1/runs/{RUN_ID}/calls/(\d+):(complete|abandon)", path)
        if ended is None:
            return {}
        step = self.steps[int(ended[1]) - 1]
        assert step["client_call_id"] == body["client_call_id"]
        if ended[2] == "abandon":
            step["status"] = "abandoned"
        elif body.get("outcome_unknown"):
            step["status"] = "in_doubt"
        elif "error" in body:
            step.update(status="failed", error=body["error"])
        else:
            step.update(status="completed", result=body["result"], is_error=body.get("is_error"))
        return {}

    def begin(self, call: dict[str, Any]) -> dict[str, Any]:
        assert call["executor_id"] in self.attached
        key = f"{call['step_name']}#{call['occurrence']}"
        for step in self.steps:
            if step["client_call_id"] == call["client_call_id"]:
                break
            if step["step_key"] == key and step["pass_id"] != call["pass_id"]:
                if step["status"] == "completed":
                    return {
                        "action": "replay",
                        "seq": step["seq"],
                        "step_key": key,
                        "result": step["result"],
                        "is_error": step["is_error"],
                    }
                if step["status"] == "in_doubt":
                    reason = "it may have run"
                    return {"action": "deny", "seq": 1, "step_key": key, "reason": reason}
        else:
            step = {**call, "kind": "tool", "step_key": key, "status": "running"}
            step["seq"] = len(self.steps) + 1
            self.steps.append(step)
        args = step["args"]
        return {"action": "execute", "seq": step["seq"], "step_key": key, "effective_args": args}


@pytest.fixture(autouse=True)
def journal(monkeypatch: pytest.MonkeyPatch) -> Iterator[FakeJournal]:
    fake = FakeJournal()

    class Attachment:
        def __init__(self, _: object, executor: dict[str, Any]) -> None:
            self.executor_id = executor["executor_id"]
            self.attached = threading.Event()

        def start(self) -> None:
            fake.attached.add(self.executor_id)
            self.attached.set()

        def end(self) -> None:
            fake.attached.discard(self.executor_id)

    async def handle_async(_: object, request: httpx.Request) -> httpx.Response:
        await asyncio.sleep(0)
        return fake.handle(request)

    monkeypatch.setattr(_run, "Attachment", Attachment)
    monkeypatch.setattr(httpx.HTTPTransport, "handle_request", lambda _, r: fake.handle(r))
    monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", handle_async)
    monkeypatch.delenv("CONTINUA_RUN_ID", raising=False)
    yield fake
    assert not _run._active, "each pass leaves"


def times(count: int, path_end: str) -> Callable[[str], None]:
    """Break the connection of the first requests to the path."""
    left = count

    def fail(path: str) -> None:
        nonlocal left
        if path.endswith(path_end) and left > 0:
            left -= 1
            raise httpx.ReadError("the connection broke")

    return fail


def test_a_tool_outside_of_a_run_is_the_function() -> None:
    @continua.tool
    def add(a: int, b: int = 2) -> tuple[int, ...]:
        return (a, b)

    assert add(1) == (1, 2)
    assert add.__name__ == "add"


def test_the_begin_of_a_call(journal: FakeJournal) -> None:
    @continua.tool(effect="read", name="search", step="search-{query}-{page}")
    def find(query: str, page: int = 1, **options: Any) -> tuple[int, int]:
        return (page, 2)

    with continua.run("agent", key="k"):
        assert find("x", page=3, size=5) == [3, 2], "the caller gets the JSON form"
    created = journal.requests[0]
    assert created == ("/v1/runs", {"origin": "sdk", "name": "agent", "run_key": "k"})
    begin = journal.paths("calls:begin")[0]
    assert begin["args"] == {"query": "x", "page": 3, "options": {"size": 5}}
    assert (begin["kind"], begin["tool"], begin["effect_hint"]) == ("tool", "search", "read")
    assert (begin["step_name"], begin["occurrence"]) == ("search-x-3", 1)
    assert journal.status == "completed"


@pytest.mark.parametrize(
    ("value", "text"),
    [
        (object(), "the argument 'x' of 'act' is a object"),
        ({1}, "the argument 'x' of 'act' is a set"),
        (float("nan"), "the argument 'x' of 'act' is nan"),
        ([{"a": b"b"}], r"the argument 'x' of 'act'\[0\]\['a'\] is a bytes"),
        ({1: 2}, "the argument 'x' of 'act' has the key 1"),
        ("\ud800", "the argument 'x' of 'act' has a character"),
    ],
    ids=["object", "set", "nan", "nested", "key", "surrogate"],
)
def test_an_argument_without_a_json_form(journal: FakeJournal, value: Any, text: str) -> None:
    @continua.tool
    def act(x: Any) -> None:
        pytest.fail("the tool must not run")

    with continua.run("agent", key="k"), pytest.raises(TypeError, match=text):
        act(value)
    assert journal.steps == []


def test_begin_and_complete_are_sent_again_when_the_answer_is_lost(journal: FakeJournal) -> None:
    ran = []

    @continua.tool
    def act() -> str:
        ran.append(1)
        return "done"

    for path in ("calls:begin", ":complete"):
        journal.after = times(2, path)
        with continua.run("agent", key="k"):
            assert act() == "done"
        journal.status = "open"
    assert len(journal.steps) == 1
    assert ran == [1]


def test_a_tool_does_not_run_without_the_journal(journal: FakeJournal) -> None:
    @continua.tool
    def act() -> None:
        pytest.fail("the tool must not run")

    with continua.run("agent", key="k", timeout=0.1):
        # The server got the begin, and the SDK does not know it.
        journal.after = times(100, "calls:begin")
        with pytest.raises(continua.NetworkError, match="act#1 did not run"):
            act()
    lost = journal.steps[0]["client_call_id"]
    assert [body["client_call_id"] for body in journal.paths("calls:withdraw")] == [lost]


def test_a_result_that_the_server_did_not_get(journal: FakeJournal) -> None:
    @continua.tool
    def act() -> str:
        return "done"

    with continua.run("agent", key="k", timeout=0.1):
        journal.before = lambda path: times(100, ":complete")(path)
        with pytest.raises(continua.ResultNotRecordedError, match="act#1: the call ran"):
            act()
        journal.before = lambda path: None
    assert journal.steps[0]["status"] == "completed", "the end of the block sends it again"


def test_a_result_that_the_server_refuses(
    journal: FakeJournal, caplog: pytest.LogCaptureFixture
) -> None:
    refused = iter([httpx.Response(413, json={"code": "too_large", "message": "over 64 MiB"})])
    journal.before = lambda path: next(refused, None) if path.endswith(":complete") else None

    @continua.tool
    def act() -> str:
        return "large"

    with continua.run("agent", key="k"):
        assert act() == "large"
    assert journal.steps[0]["status"] == "failed"
    assert "over 64 MiB" in journal.steps[0]["error"]
    assert "act#1 is not kept" in caplog.text


@pytest.mark.parametrize(("effect", "status"), [("write", "in_doubt"), ("read", "abandoned")])
def test_a_result_without_a_json_form(journal: FakeJournal, effect: Any, status: str) -> None:
    @continua.tool(effect=effect)
    def act() -> Any:
        return object()

    with (
        pytest.raises(continua.ResultNotRecordedError, match="the result is a object"),
        continua.run("agent", key="k"),
    ):
        act()
    assert journal.steps[0]["status"] == status


@pytest.mark.parametrize("interrupt", [KeyboardInterrupt, SystemExit])
def test_an_interrupt_leaves_a_write_in_doubt(
    journal: FakeJournal, interrupt: type[BaseException]
) -> None:
    @continua.tool
    def act() -> None:
        raise interrupt

    with pytest.raises(interrupt), continua.run("agent", key="k"):
        act()
    assert journal.steps[0]["status"] == "in_doubt"
    with pytest.raises(continua.CallDeniedError, match="may have run"), continua.run("a", key="k"):
        act()


async def test_a_cancelled_write_is_in_doubt_before_the_next_call(journal: FakeJournal) -> None:
    @continua.tool
    async def slow() -> None:
        await asyncio.sleep(60)

    @continua.tool(effect="read")
    async def look() -> str:
        await asyncio.sleep(60 if look_slowly else 0)
        return "seen"

    look_slowly = True
    async with continua.run("agent", key="k"):
        for call in (slow, look):
            with pytest.raises(asyncio.TimeoutError):
                await asyncio.wait_for(call(), 0.05)
        look_slowly = False
        assert await look() == "seen"
        statuses = [(step["step_key"], step["status"]) for step in journal.steps]
    # A read that broke off does not count, so the next one has its number.
    assert statuses == [("slow#1", "in_doubt"), ("look#1", "abandoned"), ("look#1", "completed")]


async def test_calls_at_the_same_time_need_their_own_step_names(journal: FakeJournal) -> None:
    @continua.tool
    async def refund(order: str) -> str:
        await asyncio.sleep(0.01)
        return order

    async with continua.run("agent", key="k"):
        results = await asyncio.gather(refund("a"), refund("b"), return_exceptions=True)
        assert results[0] == "a"
        assert isinstance(results[1], continua.StepNameError)
        assert await refund("b") == "b", "one after the other is a loop"
    assert [step["step_key"] for step in journal.steps] == ["refund#1", "refund#2"]


def test_one_step_name_for_two_tools(journal: FakeJournal) -> None:
    first = continua.tool(name="act")(lambda: 1)
    second = continua.tool(step="act")(lambda: 2)
    with continua.run("agent", key="k"):
        assert first() == 1
        with pytest.raises(continua.StepNameError, match="Two tools"):
            second()


def test_the_object_of_a_method_is_not_recorded(journal: FakeJournal) -> None:
    class Account:
        def __init__(self, name: str) -> None:
            self.name = name

        @continua.tool
        def pay(self, amount: int) -> str:
            return f"{self.name} {amount}"

        @continua.tool(step="close-{number}")
        def close(self, number: int) -> str:
            return self.name

    one, two = Account("one"), Account("two")
    with continua.run("agent", key="k"):
        assert one.pay(1) == "one 1"
        assert journal.steps[0]["args"] == {"amount": 1}
        with pytest.raises(continua.StepNameError, match="another object"):
            two.pay(1)
        assert (one.close(1), two.close(2)) == ("one", "two")


def test_a_thread_without_the_run(journal: FakeJournal) -> None:
    results: list[Any] = []

    @continua.tool
    def act() -> str:
        return "ran"

    def call() -> None:
        try:
            results.append(act())
        except continua.ContinuaError as error:
            results.append(str(error))

    with continua.run("agent", key="k"):
        for target in (call, lambda: context.run(call)):
            context = contextvars.copy_context()
            thread = threading.Thread(target=target)
            thread.start()
            thread.join()
    assert "copy_context" in results[0]
    assert results[1] == "ran"
    assert len(journal.steps) == 1


def test_a_forked_process_does_not_use_the_run(
    journal: FakeJournal, monkeypatch: pytest.MonkeyPatch
) -> None:
    act = continua.tool(name="act")(lambda: None)
    with continua.run("agent", key="k"):
        pid = os.getpid()
        monkeypatch.setattr(os, "getpid", lambda: pid + 1)
        with pytest.raises(continua.ContinuaError, match="forked"):
            act()


def test_a_second_block_of_a_run_that_is_active(journal: FakeJournal) -> None:
    with continua.run("agent", key="k"):
        with pytest.raises(continua.RunBusyError), continua.run("agent", key="k"):
            pytest.fail("the block must not run")


@pytest.mark.parametrize(("other", "ran"), [("another-pass", []), ("shim", [1])])
def test_another_pass_that_starts_at_the_same_time(
    journal: FakeJournal, other: str, ran: list[int]
) -> None:
    done = []

    @continua.tool
    def act() -> None:
        done.append(1)

    def other_begins(path: str) -> None:
        if path.endswith("calls:begin"):
            journal.steps.append({"executor_id": other, "status": "running"})

    journal.attached.add(other)
    journal.after = other_begins
    try:
        with continua.run("agent", key="k"):
            act()
    except continua.RunBusyError:
        assert journal.steps[0]["status"] == "abandoned"
    assert done == ran


async def test_a_task_that_outlives_the_block(journal: FakeJournal) -> None:
    @continua.tool
    async def act() -> str:
        await release.wait()
        return "late"

    release = asyncio.Event()
    with pytest.raises(continua.ContinuaError, match="still run: act"):
        async with continua.run("agent", key="k"):
            task = asyncio.create_task(act())
            while not journal.steps:
                await asyncio.sleep(0)
    release.set()
    assert await task == "late"
    assert journal.steps[0]["status"] == "completed", "the server takes a late result"
    assert journal.status == "open"


def test_the_run_of_the_environment(journal: FakeJournal, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("CONTINUA_RUN_ID", RUN_ID)
    monkeypatch.setattr(_run, "_bound", {})
    for _ in range(2):
        with continua.run("agent", key="k") as run:
            assert run.run_id == RUN_ID
    assert not [path for path, _ in journal.requests if path == "/v1/runs"], "no second run"
    assert journal.status == "open", "`continua run` ends it"
    with pytest.raises(continua.RunBusyError, match="One run has one key"):
        with continua.run("agent", key="other"):
            pytest.fail("the block must not run")


def test_a_recorded_result_with_other_arguments_warns(
    journal: FakeJournal, caplog: pytest.LogCaptureFixture
) -> None:
    answer = {"action": "replay", "seq": 1, "step_key": "act#1", "result": 1, "diverged": True}
    journal.begin = lambda call: answer  # type: ignore[method-assign]
    act = continua.tool(name="act")(lambda: 2)
    with caplog.at_level(logging.WARNING, "continua"), continua.run("agent", key="k"):
        assert act() == 1
        answer["truncated"] = True
        with pytest.raises(continua.ResultNotRecordedError, match="over 8 MiB"):
            act()
    assert "act#1 got its recorded result, but it ran with other arguments" in caplog.text


def test_what_the_decorator_refuses() -> None:
    with pytest.raises(NotImplementedError, match="5.4"):
        continua.tool(undo="irreversible")
    with pytest.raises(NotImplementedError, match="5.4"):
        continua.tool(approval=True)
    with pytest.raises(ValueError, match="effect"):
        continua.tool(effect="maybe")  # type: ignore[call-overload]
    with pytest.raises(ValueError, match="{order}"):
        continua.tool(step="refund-{order}")(lambda amount: amount)
    with pytest.raises(TypeError, match="generator"):

        @continua.tool
        def stream() -> Iterator[int]:
            yield 1

    with pytest.raises(ValueError, match="key"):
        continua.run("agent", key="")
