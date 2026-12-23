"""Tests of continua.run and @continua.tool against a scripted journal, so CI runs them without
the `continua` binary. tests/test_run_e2e.py has the tests with the real server.
"""

from __future__ import annotations

import asyncio
import contextlib
import contextvars
import json
import logging
import multiprocessing
import os
import re
import socket
import threading
import time
from collections.abc import Callable, Iterator
from typing import Any

import httpx
import pytest

import continua
from continua import _journal, _run, _undo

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
        if path.endswith("/undo"):
            return {"run_id": RUN_ID, "items": []}
        if path == "/v1/executors/poll":
            return None
        if path.startswith("/v1/executors/"):
            return {"attached": path.rsplit("/", 1)[1] in self.attached}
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
            if step["status"] == "running":
                step["status"] = "in_doubt"
            elif body["undelivered"]:
                step["owed"] = True
        elif "error" in body:
            step.update(status="failed", error=body["error"])
        else:
            step.update(status="completed", result=body["result"], is_error=body.get("is_error"))
            step["owed"] = body["undelivered"]
        return {}

    def begin(self, call: dict[str, Any]) -> dict[str, Any]:
        assert call["executor_id"] in self.attached
        name = call.get("step_name")
        if name is None:
            name = f"{call['server']}/{call['tool']}:{json.dumps(call['args'], sort_keys=True)}"
        call = {**call, "name": name}
        key = f"{name}#{call['occurrence']}"
        for step in self.steps:
            mine = step["pass_id"] == call["pass_id"]
            if step["client_call_id"] == call["client_call_id"]:
                return self.action(step)
            if step.get("owed") and mine and step["name"] == name:
                step.update(owed=False, client_call_id=call["client_call_id"])
                return {**self.action(step), "reason": "The result of an earlier equal call."}
            if step["step_key"] == key and not mine:
                failed_read = step["effect_hint"] == "read" and step.get("is_error")
                if step["status"] == "completed" and not failed_read:
                    # The step belongs to the later call from now on.
                    step.update({name: call[name] for name in ("client_call_id", "pass_id")})
                    return self.action(step)
                if step["status"] == "in_doubt" or (
                    step["status"] == "failed" and step["effect_hint"] == "write"
                ):
                    return self.action(step)
        step = {**call, "step_key": key, "status": "running"}
        step["seq"] = len(self.steps) + 1
        self.steps.append(step)
        return self.action(step)

    def action(self, step: dict[str, Any]) -> dict[str, Any]:
        answer = {"seq": step["seq"], "step_key": step["step_key"]}
        if step["status"] == "completed":
            result = {"result": step["result"], "is_error": step["is_error"]}
            return {**answer, "action": "replay", **result}
        if step["status"] == "failed":
            return {**answer, "action": "deny", "reason": step["error"], "recorded": True}
        if step["status"] == "in_doubt":
            return {**answer, "action": "deny", "reason": "it may have run"}
        return {**answer, "action": "execute", "effective_args": step["args"]}


@pytest.fixture(autouse=True)
def journal(monkeypatch: pytest.MonkeyPatch) -> Iterator[FakeJournal]:
    fake = FakeJournal()

    class Attachment:
        taken = False

        def __init__(self, _: object, executor: dict[str, Any]) -> None:
            self.executor = executor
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


@pytest.mark.parametrize("code", ["http_error", "engine_owned_elsewhere"])
def test_an_end_that_the_server_cannot_take_now_stays(journal: FakeJournal, code: str) -> None:
    """Without it the next equal call would run the write again."""
    ran: list[str] = []

    @continua.tool
    def act() -> str:
        ran.append("act")
        return "done"

    status = 409 if code == "engine_owned_elsewhere" else 503
    down = httpx.Response(status, json={"code": code, "message": "not now"})
    with continua.run("agent", key="k", timeout=0.1):
        journal.before = lambda path: down if path.endswith(":complete") else None
        with pytest.raises(continua.ResultNotRecordedError):
            act()
        with pytest.raises(continua.JournalError, match="not now"):
            act()
        journal.before = lambda path: None
        assert act() == "done"
    assert ran == ["act"]


def test_a_damaged_result_does_not_hold_the_next_calls(journal: FakeJournal) -> None:
    ran: list[int] = []

    @continua.tool(effect="read")
    def look(n: int) -> int:
        ran.append(n)
        return n

    damaged = httpx.Response(500, json={"code": "payload_damaged", "message": "damaged"})
    answers = iter([damaged])
    journal.before = lambda path: next(answers, None) if path.endswith("calls:begin") else None
    with continua.run("agent", key="k"):
        with pytest.raises(continua.JournalError, match="damaged"):
            look(1)
        assert look(2) == 2
    assert ran == [2]


async def test_a_lost_call_that_the_server_cannot_settle_now_holds_the_next_one(
    journal: FakeJournal,
) -> None:
    ran: list[str] = []

    @continua.tool
    async def act() -> str:
        ran.append("act")
        return "done"

    def cancel(path: str) -> None:
        if path.endswith("calls:begin"):
            journal.after = lambda path: None
            raise asyncio.CancelledError

    with pytest.raises(ConnectionError):
        async with continua.run("agent", key="k"):
            await act()
            raise ConnectionError
    down = httpx.Response(503, json={"code": "engine_busy", "message": "not now"})
    async with continua.run("agent", key="k", timeout=0.1):
        journal.after = cancel  # the recorded result does not arrive
        with pytest.raises(asyncio.CancelledError):
            await act()
        journal.before = lambda path: down if path.endswith(":complete") else None
        with pytest.raises(continua.JournalError, match="not now"):
            await act()
        journal.before = lambda path: None
        assert await act() == "done"
    assert ran == ["act"]


def test_a_kept_result_is_logged(journal: FakeJournal, caplog: pytest.LogCaptureFixture) -> None:
    @continua.tool
    def act() -> str:
        return "done"

    with continua.run("agent", key="k", timeout=0.1):
        journal.before = times(100, ":complete")
        with pytest.raises(continua.ResultNotRecordedError):
            act()
        journal.before = lambda path: None
        assert "did not run" not in caplog.text
        assert act() == "done"
    assert "act#1 did not run. It got the recorded result of an earlier equal call" in caplog.text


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


def test_the_effect_of_the_policy_counts_for_an_interrupt(journal: FakeJournal) -> None:
    """The tool says that it reads, but the policy says that it writes: it does not run twice."""
    begin = journal.begin
    journal.begin = lambda call: {**begin(call), "effect": "write"}  # type: ignore[method-assign]

    @continua.tool(effect="read")
    def act() -> None:
        raise KeyboardInterrupt

    with pytest.raises(KeyboardInterrupt), continua.run("agent", key="k"):
        act()
    assert journal.steps[0]["status"] == "in_doubt"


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
        with monkeypatch.context() as child:
            child.setattr(os, "getpid", lambda: pid + 1)
            with pytest.raises(continua.ContinuaError, match="forked"):
                act()


def test_a_second_block_of_a_run_that_is_active(journal: FakeJournal) -> None:
    with continua.run("agent", key="k"):
        with pytest.raises(continua.RunBusyError), continua.run("agent", key="k"):
            pytest.fail("the block must not run")


def refuse(code: str, *paths: str) -> Callable[[str], httpx.Response | None]:
    """Refuse the requests to the paths as the server does."""

    def before(path: str) -> httpx.Response | None:
        body = {"code": code, "message": "the server says why"}
        return httpx.Response(409, json=body) if path.endswith(paths) else None

    return before


def test_a_run_that_another_process_holds(
    journal: FakeJournal, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(_run, "_DETACH_WAIT", 0.1)
    journal.before = refuse("run_busy", "/executors")
    with pytest.raises(continua.RunBusyError, match="Another process"):
        with continua.run("agent", key="k"):
            pytest.fail("the block must not run")

    asked = []

    def busy_twice(path: str) -> httpx.Response | None:
        asked.append(path)
        return refuse("run_busy", "/executors")(path) if asked.count("/v1/executors") < 3 else None

    journal.before = busy_twice
    with continua.run("agent", key="k"):
        pass
    executor = journal.paths("/executors")[0]
    assert executor["client_info"] == {"name": "agent", "key": "k"}


def test_a_pass_that_lost_its_run(journal: FakeJournal) -> None:
    @continua.tool
    def act() -> None:
        pytest.fail("the tool must not run")

    with pytest.raises(continua.RunBusyError), continua.run("agent", key="k"):
        journal.before = refuse("run_taken", "/executors", "calls:begin")
        with pytest.raises(continua.RunBusyError):
            act()
    assert journal.status == "open", "the later pass ends the run"


def test_nested_calls_count_for_their_outer_call(journal: FakeJournal) -> None:
    ran: list[str] = []

    @continua.tool
    def notify(text: str) -> str:
        ran.append(text)
        return text

    @continua.tool
    def refund(order: str) -> str:
        notify(f"start {order}")
        return notify(f"refund {order}")

    @continua.tool(effect="read")
    def peek() -> None:
        ran.append("peek")

    @continua.tool(effect="read")
    def look() -> str:
        peek()
        if attempt == 0:
            raise LookupError("not there yet")
        return "seen"

    for attempt in range(2):
        with pytest.raises(ConnectionError), continua.run("agent", key="k"):
            assert refund("a") == "refund a"
            assert notify("after a") == "after a"
            assert refund("b") == "refund b"
            if attempt == 0:
                with pytest.raises(continua.ToolError):
                    look()
            else:
                assert look() == "seen"
                assert notify("new") == "new"
            raise ConnectionError
    assert ran == ["start a", "refund a", "after a", "start b", "refund b", "peek", "new"]
    assert [step["step_key"] for step in journal.steps] == [
        *("refund#1", "refund#1 > notify#1", "refund#1 > notify#2", "notify#1"),
        *("refund#2", "refund#2 > notify#1", "refund#2 > notify#2"),
        *("look#1", "look#1 > peek#1", "look#1", "notify#2"),
    ]


async def test_nested_calls_of_tools_that_run_at_the_same_time(journal: FakeJournal) -> None:
    @continua.tool
    async def log(text: str) -> str:
        await asyncio.sleep(0.01)
        return text

    @continua.tool(step="refund-{order}")
    async def refund(order: str) -> str:
        return await log(order)

    async with continua.run("agent", key="k"):
        assert await asyncio.gather(refund("a"), refund("b")) == ["a", "b"]
        assert await log("top") == "top"
    assert {step["step_key"] for step in journal.steps} >= {
        *("refund-a#1 > log#1", "refund-b#1 > log#1", "log#1"),
    }


def test_a_step_name_that_looks_nested(journal: FakeJournal) -> None:
    @continua.tool(step="{name}")
    def act(name: str) -> str:
        return name

    with continua.run("agent", key="k"):
        with pytest.raises(continua.StepNameError, match="marks a tool that another tool calls"):
            act("process#1 > notify")
        assert act("process#1>notify") == "process#1>notify"
    assert len(journal.steps) == 1


async def test_each_end_says_whether_the_program_got_it(journal: FakeJournal) -> None:
    @continua.tool
    async def act(how: str) -> Any:
        if how == "raise":
            raise ValueError(how)
        if how == "slow":
            await asyncio.sleep(60)
        return object() if how == "object" else how

    async with continua.run("agent", key="k"):
        for how in ("return", "raise", "object", "slow"):
            with contextlib.suppress(continua.ContinuaError, asyncio.TimeoutError):
                await asyncio.wait_for(act(how), 0.05)
    ends = [(end["undelivered"], "outcome_unknown" in end) for end in journal.paths(":complete")]
    assert ends == [(False, False), (False, False), (True, True), (True, True)]


def test_a_refused_result_of_a_cancelled_call_still_ends_the_step(journal: FakeJournal) -> None:
    @continua.tool
    def act() -> str:
        return "large"

    def interrupt(path: str) -> httpx.Response | None:
        if path.endswith(":complete"):
            journal.before = too_large
            raise KeyboardInterrupt
        return None

    refused = iter([httpx.Response(413, json={"code": "too_large", "message": "over 64 MiB"})])

    def too_large(path: str) -> httpx.Response | None:
        return next(refused, None) if path.endswith(":complete") else None

    journal.before = interrupt
    with pytest.raises(KeyboardInterrupt), continua.run("agent", key="k"):
        act()
    assert journal.steps[0]["status"] == "failed"
    assert journal.paths(":complete")[0]["undelivered"] is True


def test_a_recorded_error_of_a_write_says_how_to_go_on(journal: FakeJournal) -> None:
    @continua.tool
    def pay() -> None:
        raise ValueError("no money")

    for _ in range(2):
        with pytest.raises(continua.ToolError) as raised, continua.run("agent", key="k"):
            pay()
    assert raised.value.message == "no money"
    assert f"continua run --fork {RUN_ID} --through 0 -- COMMAND" in str(raised.value)


def test_a_process_that_a_block_started(
    journal: FakeJournal, monkeypatch: pytest.MonkeyPatch
) -> None:
    act = continua.tool(name="act")(lambda: "ran")
    with continua.run("agent", key="k"):
        inherited = os.environ["CONTINUA_ACTIVE_RUN"]
    assert "CONTINUA_ACTIVE_RUN" not in os.environ
    assert act() == "ran"

    monkeypatch.setenv("CONTINUA_ACTIVE_RUN", inherited)
    with pytest.raises(continua.ContinuaError, match=f"the block of the run {RUN_ID}"):
        act()
    journal.status = "open"
    with continua.run("child", key="its own"):
        assert act() == "ran"
    assert os.environ["CONTINUA_ACTIVE_RUN"] == inherited


def test_a_worker_that_is_older_than_the_block_warns(
    monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture
) -> None:
    monkeypatch.setattr(_run, "_warned", False)
    monkeypatch.setattr(multiprocessing, "parent_process", object)
    act = continua.tool(name="act")(lambda: "ran")
    assert (act(), act()) == ("ran", "ran")
    assert caplog.text.count("without a journal in a worker process") == 1


@pytest.mark.skipif(not hasattr(os, "fork"), reason="needs fork")
@pytest.mark.filterwarnings("ignore:.*fork:DeprecationWarning")
def test_a_forked_process_that_leaves_the_block(journal: FakeJournal) -> None:
    """A real fork: the child goes through the end of the tool and of the block."""
    read, write = os.pipe()
    child = -1

    @continua.tool
    def split() -> None:
        nonlocal child
        child = os.fork()

    outcome = "ended"
    try:
        with continua.run("agent", key="k"):
            split()
    except BaseException as error:
        outcome = str(error)
    finally:
        if child == 0:  # it must not go on with the tests
            last = journal.requests[-1][0].rsplit("/", 1)[1]
            os.write(write, json.dumps([outcome, last, journal.status]).encode())
            os._exit(0)
    os.waitpid(child, 0)
    outcome_there, last_there, status_there = json.loads(os.read(read, 4096))
    os.close(read)
    os.close(write)
    assert "is a fork of" in outcome_there
    assert (last_there, status_there) == ("calls:begin", "open")
    assert (outcome, journal.status) == ("ended", "completed")


async def test_a_forked_process_that_leaves_an_async_block(
    journal: FakeJournal, monkeypatch: pytest.MonkeyPatch
) -> None:
    pid = os.getpid()
    async with continua.run("agent", key="k") as run:
        with monkeypatch.context() as child:
            child.setattr(os, "getpid", lambda: pid + 1)
            await run.__aexit__(None, None, None)
        assert (journal.status, _run._active) == ("open", {RUN_ID: ("agent", "k")})
    assert journal.status == "completed"


def test_a_gate_wait_on_a_silent_server_ends(monkeypatch: pytest.MonkeyPatch) -> None:
    """The host takes connections and never answers, as one that drops packets."""
    monkeypatch.setattr(_journal, "REQUEST_TIMEOUT", 0.5)
    with socket.create_server(("127.0.0.1", 0)) as silent:
        endpoint = f"http://127.0.0.1:{silent.getsockname()[1]}"
        journal = _journal.Journal(endpoint, httpx.Headers(), 0.5)
        monkeypatch.undo()  # the real transport
        monkeypatch.setattr(_journal, "REQUEST_TIMEOUT", 0.5)
        started = time.monotonic()
        with pytest.raises(continua.NetworkError, match="does not answer"):
            journal.drive(journal.request("POST", "/v1/claim", {}, hold=1.0))
        assert time.monotonic() - started < 10
        journal.close()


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
    for _ in range(2):
        with continua.run("agent", key="k") as run:
            assert run.run_id == RUN_ID
    assert not [path for path, _ in journal.requests if path == "/v1/runs"], "no second run"
    assert journal.status == "open", "`continua run` ends it"
    journal.before = refuse("run_has_other_key", "/executors")
    with pytest.raises(continua.RunBusyError, match="says why. One run has one name and one key"):
        with continua.run("agent", key="other"):
            pytest.fail("the block must not run")
    journal.before = lambda path: None
    with continua.run("agent", key="k"):
        with pytest.raises(continua.RunBusyError, match="once for each key"):
            with continua.run("agent", key="inner"):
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


def test_on_failure_takes_only_undo() -> None:
    with pytest.raises(ValueError, match="on_failure"):
        continua.run("agent", key="k", on_failure="retry")  # type: ignore[arg-type]


def test_a_block_that_raised_stays_open_without_on_failure(journal: FakeJournal) -> None:
    with pytest.raises(ValueError, match="stop"), continua.run("agent", key="k"):
        raise ValueError("stop")
    assert journal.status == "open"
    assert not journal.paths("/undo")


@pytest.mark.parametrize("path", ["/undo", "/poll"])
def test_an_undo_that_breaks_off_keeps_the_error_of_the_block(
    journal: FakeJournal, caplog: pytest.LogCaptureFixture, path: str
) -> None:
    run = continua.run("agent", key="k", timeout=0.2, on_failure="undo")
    with pytest.raises(ValueError, match="stop"), run:
        journal.before = times(100, path)
        raise ValueError("stop")
    assert "broke off" in caplog.text
    assert "start the program again with the same key" in caplog.text
    assert journal.status == "open", "the next pass goes on with the undo"


class GroupError(Exception):
    """Stands for an ExceptionGroup, which Python 3.10 does not have."""

    def __init__(self, *exceptions: Exception) -> None:
        self.exceptions = exceptions


@pytest.mark.parametrize(
    ("error", "failure"),
    [
        (ValueError(), True),
        (GroupError("no exceptions"), True),  # type: ignore[arg-type]
        (KeyboardInterrupt(), False),
        (asyncio.CancelledError(), False),
        (continua.NetworkError(), False),
        (GroupError(continua.NetworkError(), continua.AuthenticationError()), False),
        (GroupError(continua.NetworkError(), GroupError(ValueError())), True),
        (continua.RunBusyError("busy", RUN_ID), False),
        (continua.RunEndedError("ended", RUN_ID, "ended"), False),
        (continua.RunEndedError("ended", "another run", "completed"), True),
        (continua.JournalError("starts", "engine_owned_elsewhere", 409), False),
        (continua.JournalError("too large", "invalid_request", 413), True),
        (continua.ResultNotRecordedError("act#1", "away", server_away=True), False),
        (continua.ResultNotRecordedError("act#1", "no JSON"), True),
        (continua.GateRejectedError("act#1", "no", "g1", None), True),
    ],
)
def test_which_errors_undo_a_run(error: BaseException, failure: bool) -> None:
    assert _undo.is_failure(error, RUN_ID) is failure


def test_a_pass_that_lost_the_run_undoes_nothing(
    journal: FakeJournal, caplog: pytest.LogCaptureFixture
) -> None:
    def taken(path: str) -> httpx.Response | None:
        if path != "/v1/executors":
            return None
        return httpx.Response(409, json={"code": "run_taken", "message": "taken"})

    with (
        pytest.raises(ValueError, match="stop"),
        continua.run("agent", key="k", on_failure="undo"),
    ):
        journal.before = taken
        raise ValueError("stop")
    assert "Another process works on the run" in caplog.text
    assert [body for body in journal.paths("/undo") if body] == [], "it plans no undo"
    assert journal.status == "open"


async def test_a_call_that_waits_does_not_run_after_its_block_raised(journal: FakeJournal) -> None:
    ran = False
    decided = asyncio.Event()

    @continua.tool
    async def act() -> None:
        nonlocal ran
        ran = True

    begin = journal.begin
    gate = {"id": "g1", "kind": "divergence", "status": "pending"}
    journal.begin = lambda call: {**begin(call), "action": "wait", "gate": gate}  # type: ignore[method-assign]

    def claim(path: str) -> httpx.Response | None:
        if not path.endswith(":claim"):
            return None
        if not decided.is_set():
            return httpx.Response(204)
        return httpx.Response(200, json=journal.action(journal.steps[0]))

    journal.before = claim
    with pytest.raises(ValueError, match="stop"):
        async with continua.run("agent", key="k", on_failure="undo"):
            waiting = asyncio.create_task(act())
            await asyncio.sleep(0.05)
            raise ValueError("stop")
    decided.set()
    with pytest.raises(continua.ContinuaError, match="act#1 did not run"):
        await waiting
    assert not ran
    assert journal.steps[0]["status"] == "abandoned"


@pytest.mark.parametrize("planned", [False, True])
def test_a_pass_sees_an_undo_that_began_before_it_took_the_run(
    journal: FakeJournal, planned: bool
) -> None:
    item = {"seq": 1, "step_name": "act", "state": "done", "blocks_plan": False}

    def before(path: str) -> httpx.Response | None:
        taken = any(path == "/v1/executors" for path, _ in journal.requests)
        if path.endswith("/undo") and taken and planned:
            return httpx.Response(200, json={"run_id": RUN_ID, "items": [item]})
        return None

    journal.before = before
    run = continua.run("agent", key="k", on_failure="undo")
    if planned:
        with pytest.raises(continua.RunEndedError, match="undone: act"), run:
            raise AssertionError("the block ran")
        assert journal.status == "failed"
    else:
        with run:
            pass
        assert journal.status == "completed"


GATE = {"id": "g1", "status": "rejected", "decision": {"verdict": "reject", "comment": "no"}}


def rejected_step(journal: FakeJournal, status: str) -> None:
    """Give the run a step that a user rejected in an earlier pass."""
    step = {"step_key": "act#1", "seq": 1, "client_call_id": "before", "pass_id": "before"}
    journal.steps.append(
        {**step, "status": status, "effect_hint": "write", "error": "it was rejected"}
    )

    def lookup(path: str) -> httpx.Response | None:
        if path.endswith("/steps/1"):
            return httpx.Response(200, json={"seq": 1, "gate_id": "g1"})
        return httpx.Response(200, json=GATE) if path == "/v1/gates/g1" else None

    journal.before = lookup


@pytest.mark.parametrize(
    ("status", "error"),
    [
        ("failed", continua.GateRejectedError),
        # The denial is about the step of another call, so its gate says nothing about this one.
        ("in_doubt", continua.CallDeniedError),
    ],
)
def test_only_the_rejected_call_raises_the_rejection(
    journal: FakeJournal, status: str, error: type[Exception]
) -> None:
    @continua.tool
    def act() -> None:
        raise AssertionError("it does not run")

    rejected_step(journal, status)
    with pytest.raises(continua.CallDeniedError) as denied, continua.run("a", key="k"):
        act()
    assert type(denied.value) is error


def test_a_rejection_that_cannot_be_read_is_no_other_denial(journal: FakeJournal) -> None:
    @continua.tool
    def act() -> None:
        raise AssertionError("it does not run")

    rejected_step(journal, "failed")
    lookup = journal.before

    def away(path: str) -> httpx.Response | None:
        if path.endswith("/steps/1"):
            raise httpx.ConnectError("away")
        return lookup(path)

    journal.before = away
    with pytest.raises(continua.NetworkError), continua.run("a", key="k", timeout=0.2):
        act()
