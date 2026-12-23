"""End-to-end tests of on_failure="undo" with a real server (#609).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import asyncio
import json
import signal
import subprocess
import sys
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import httpx
import pytest

import continua
from tests.local_server import CONTINUA_BIN
from tests.test_run_e2e import (  # noqa: F401
    Decider,
    environment,
    get,
    key,
    post,
    run_of,
    server,
)

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")

# Books twice and then fails. Each call leaves a line in a file. MODE says where it dies.
AGENT = """
import json, os, signal, sys
import continua

effects, key, mode = sys.argv[1:4]

def note(*line):
    with open(effects, "a") as file:
        file.write(json.dumps(line) + "\\n")

@continua.tool
def book(room):
    note("book", room)
    return {"booking": f"b-{room}"}

@continua.tool
def cancel(booking):
    note("cancel", booking)
    if mode == "die in " + booking:
        os.kill(os.getpid(), signal.SIGKILL)

with continua.run("travel", key=key, on_failure="undo"):
    book("1")
    book("2")
    if mode == "die":
        os.kill(os.getpid(), signal.SIGKILL)
    raise ValueError("no flight")
"""

UNDO_BOOK = {"tool": "cancel", "args": {"booking": "{{result.booking}}"}}


@pytest.fixture
def policy(server: str) -> Iterator[Any]:  # noqa: F811
    """Stores a policy for the tools of the program, and takes it back after the test."""

    def put(*rules: dict[str, Any]) -> None:
        base = get(server, "/v1/policy")["version"]
        body = {"base_version": base, "doc": {"servers": {"sdk": {"tools": list(rules)}}}}
        httpx.put(f"{server}/v1/policy", json=body, timeout=5.0).raise_for_status()

    yield put
    put()


class Agent:
    """Runs AGENT, and reads what it did."""

    def __init__(self, directory: Path, key: str) -> None:  # noqa: F811
        self.directory = directory
        (directory / "agent.py").write_text(AGENT)
        self.effects = directory / "effects.txt"
        self.key = key

    def start(self, mode: str = "") -> subprocess.Popen[str]:
        return subprocess.Popen(
            [sys.executable, "agent.py", str(self.effects), self.key, mode],
            cwd=self.directory,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )

    def run(self, mode: str = "") -> tuple[int, str]:
        process = self.start(mode)
        _, errors = process.communicate(timeout=60)
        return process.returncode, errors

    def done(self) -> list[str]:
        lines = self.effects.read_text().splitlines()
        return [" ".join(str(word) for word in json.loads(line)) for line in lines]


@pytest.fixture
def agent(tmp_path: Path, key: str) -> Agent:  # noqa: F811
    return Agent(tmp_path, key)


def undo_states(server: str, run_id: str) -> list[tuple[str, str]]:  # noqa: F811
    items = get(server, f"/v1/runs/{run_id}/undo")["items"]
    return [(item["step_name"], item["state"]) for item in items]


def test_a_failure_undoes_the_writes_in_reverse_order(
    server: str,  # noqa: F811
    agent: Agent,
    policy: Any,
) -> None:
    policy({"match": "book", "undo": UNDO_BOOK})
    assert agent.run("die")[0] == -signal.SIGKILL
    code, errors = agent.run()
    assert code == 1
    assert "ValueError: no flight" in errors
    assert "is over: undone: book, book" in errors
    assert agent.done() == ["book 1", "book 2", "cancel b-2", "cancel b-1"]
    run = run_of(server, "travel", agent.key)
    assert run["status"] == "failed"
    assert undo_states(server, run["id"]) == [("book", "done"), ("book", "done")]

    code, errors = agent.run()
    assert "RunEndedError" in errors
    assert "do not go on from it with a fork" in errors
    assert len(agent.done()) == 4


def test_an_undo_that_died_goes_on_and_the_program_does_not(
    server: str,  # noqa: F811
    agent: Agent,
    policy: Any,
) -> None:
    policy({"match": "book", "undo": {**UNDO_BOOK, "idempotent": True}})
    assert agent.run("die in b-2")[0] == -signal.SIGKILL
    code, errors = agent.run()
    assert "RunEndedError" in errors
    assert "ended the undo" in errors
    # The undo of the second booking may have run, and it is safe to repeat.
    assert agent.done() == ["book 1", "book 2", "cancel b-2", "cancel b-2", "cancel b-1"]
    assert run_of(server, "travel", agent.key)["status"] == "failed"


def test_an_undo_that_may_have_run_waits_for_the_user(
    server: str,  # noqa: F811
    agent: Agent,
    policy: Any,
) -> None:
    policy({"match": "book", "undo": UNDO_BOOK})
    assert agent.run("die in b-2")[0] == -signal.SIGKILL
    code, errors = agent.run()
    assert "UndoWaitsError" in errors
    assert "/v1/gates/" in errors
    assert len(agent.done()) == 3
    run = run_of(server, "travel", agent.key)
    assert run["status"] == "waiting_gate"
    Decider(server, run["id"], verdict="supply_result", result=None).join()
    code, errors = agent.run()
    assert "RunEndedError" in errors
    assert agent.done() == ["book 1", "book 2", "cancel b-2", "cancel b-1"]


def test_an_undo_that_fails_waits_for_the_user(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
    caplog: pytest.LogCaptureFixture,
) -> None:
    policy({"match": "write", "undo": {"tool": "erase", "args": {"n": "{{args.n}}"}}})
    done: list[Any] = []

    @continua.tool
    def write(n: int) -> None:
        done.append(n)

    @continua.tool
    def erase(n: int) -> None:
        if n == 2 and 2 not in done[3:]:
            done.append(2)
            raise PermissionError("locked")
        done.append(-n)

    def attempt() -> None:
        with continua.run("writer", key=key, on_failure="undo"):
            for n in (1, 2, 3):
                write(n)
            raise RuntimeError("stop")

    with pytest.raises(RuntimeError, match="stop"):
        attempt()
    assert done == [1, 2, 3, -3, 2]
    assert "PermissionError: locked" in caplog.text
    assert "waits for you: step 2 (write) is failed" in caplog.text
    with pytest.raises(continua.UndoWaitsError, match=r"undo/2:done") as waits:
        attempt()
    assert done == [1, 2, 3, -3, 2], "nothing runs before the user decides"
    post(server, f"/v1/runs/{waits.value.run_id}/undo/2:done", {"outcome": "retry"})
    with pytest.raises(continua.RunEndedError, match="undone: write, write, write"):
        attempt()
    assert done == [1, 2, 3, -3, 2, -2, -1]


async def test_an_async_block_undoes_with_async_and_plain_tools(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
) -> None:
    policy(
        {"match": "a", "undo": {"tool": "undo_a", "args": {}}},
        {"match": "b", "undo": {"tool": "undo_b", "args": {}}},
    )
    done: list[str] = []

    @continua.tool
    async def a() -> None:
        done.append("a")

    @continua.tool
    async def undo_a() -> None:
        await undo_b()  # a part of this undo, and not a step
        done.append("undo a")

    @continua.tool
    async def b() -> None:
        done.append("b")

    @continua.tool(name="undo_b")
    def plain() -> object:
        done.append("undo b")
        return object()  # nothing reads the result

    async def undo_b() -> None:
        plain()

    with pytest.raises(ZeroDivisionError):
        async with continua.run("async", key=key, on_failure="undo") as run:
            await a()
            await b()
            1 / 0  # noqa: B018
    assert done == ["a", "b", "undo b", "undo b", "undo a"]
    shown = get(server, f"/v1/runs/{run.run_id}")
    assert shown["status"] == "failed"
    kinds = [step["kind"] for step in shown["steps"]]
    assert kinds == ["tool", "tool", "undo", "undo"]


def test_an_undo_does_not_guess_between_tools_with_one_name(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
    caplog: pytest.LogCaptureFixture,
) -> None:
    policy({"match": "refund", "undo": {"tool": "charge", "args": {}}})
    done: list[str] = []

    def tools(account: str) -> tuple[Any, Any]:
        @continua.tool
        def refund() -> None:
            done.append(f"refund {account}")

        @continua.tool
        def charge() -> None:
            done.append(f"charge {account}")

        return refund, charge

    alice, bob = tools("alice"), tools("bob")
    run = continua.run("accounts", key=key, on_failure="undo")
    with pytest.raises(ValueError, match="stop"), run:
        alice[0]()
        raise ValueError("stop")
    assert "2 tools with the name 'charge'" in caplog.text
    assert done == ["refund alice"]
    assert bob


def test_a_block_in_an_undo_has_steps_of_its_own(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
) -> None:
    policy({"match": "open_it", "undo": {"tool": "close_it", "args": {}}})
    inner: list[str] = []

    @continua.tool
    def open_it() -> None: ...

    @continua.tool
    def audit() -> None: ...

    @continua.tool
    def close_it() -> None:
        with continua.run("audit", key=key) as run:
            audit()
            inner.append(run.run_id)

    with (
        pytest.raises(ValueError, match="stop"),
        continua.run("outer", key=key, on_failure="undo"),
    ):
        open_it()
        raise ValueError("stop")
    assert [s["step_key"] for s in get(server, f"/v1/runs/{inner[0]}")["steps"]] == ["audit#1"]


@pytest.mark.parametrize(
    ("undo", "why"),
    [
        ({"tool": "nothing", "args": {}}, "no @continua.tool with the name 'nothing'"),
        ({"tool": "other", "args": {"x": 1}}, "wrong arguments for 'other'"),
        ({"tool": "later", "args": {}}, "is async"),
        ({"tool": "around_later", "args": {}}, "is async"),
        ({"manual": "Call the bank."}, "Call the bank."),
    ],
)
def test_an_undo_that_the_program_cannot_run(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
    caplog: pytest.LogCaptureFixture,
    undo: dict[str, Any],
    why: str,
) -> None:
    policy({"match": "write", "undo": undo})

    @continua.tool
    def write() -> None: ...

    @continua.tool
    def other() -> None: ...

    @continua.tool
    async def later() -> None: ...

    @continua.tool
    def around_later() -> Any:
        return later.__wrapped__()  # type: ignore[attr-defined]

    def attempt() -> None:
        with continua.run("cannot", key=key, on_failure="undo"):
            write()
            raise ValueError("stop")

    with pytest.raises(ValueError, match="stop"):
        attempt()
    assert why in caplog.text
    run = run_of(server, "cannot", key)
    assert run["status"] == "inactive"
    post(server, f"/v1/runs/{run['id']}/undo/1:done", {"outcome": "done"})
    with pytest.raises(continua.RunEndedError, match="undone: write"):
        attempt()
    assert run_of(server, "cannot", key)["status"] == "failed"


def test_a_write_without_an_undo_rule_stays(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    caplog: pytest.LogCaptureFixture,
) -> None:
    @continua.tool
    def write() -> None: ...

    with (
        pytest.raises(ValueError, match="stop"),
        continua.run("none", key=key, on_failure="undo") as run,
    ):
        write()
        raise ValueError("stop")
    assert "not undone, because the policy has no undo for it: write" in caplog.text
    assert get(server, f"/v1/runs/{run.run_id}")["status"] == "failed"


@pytest.mark.parametrize("error", [KeyboardInterrupt(), SystemExit(1), continua.NetworkError()])
def test_a_program_that_stops_did_not_fail(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
    error: BaseException,
) -> None:
    policy({"match": "write", "undo": {"tool": "clear", "args": {}}})
    done: list[str] = []

    @continua.tool
    def write() -> None:
        done.append("write")

    @continua.tool
    def clear() -> None:
        done.append("clear")

    with (
        pytest.raises(type(error)),
        continua.run("stops", key=key, on_failure="undo"),
    ):
        write()
        raise error
    with continua.run("stops", key=key, on_failure="undo"):
        write()
    assert done == ["write"]
    assert run_of(server, "stops", key)["status"] == "completed"


def test_the_program_runs_an_undo_that_the_user_started(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
) -> None:
    policy({"match": "write", "undo": {"tool": "erase", "args": {}}})
    done: list[str] = []

    @continua.tool
    def write() -> None:
        done.append("write")

    @continua.tool
    def erase() -> None:
        done.append("erase")

    def attempt() -> str:
        with continua.run("late", key=key, on_failure="undo") as run:
            write()
            return run.run_id

    run_id = attempt()
    httpx.post(f"{server}/v1/runs/{run_id}/undo", json={"from_seq": 1}).raise_for_status()
    with pytest.raises(continua.RunEndedError, match="ended the undo") as ended:
        attempt()
    assert ended.value.status == "completed"
    assert done == ["write", "erase"]
    with pytest.raises(continua.RunEndedError, match="Use a new key"):
        attempt()


async def test_a_write_that_still_runs_is_a_part_of_the_undo(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
) -> None:
    policy({"match": "slow", "undo": {"tool": "unslow", "args": {"n": "{{args.n}}"}}})
    done: list[int] = []

    @continua.tool(step="slow-{n}")
    async def slow(n: int) -> None:
        await asyncio.sleep(n / 5)
        done.append(n)

    @continua.tool
    async def unslow(n: int) -> int:
        done.append(-n)
        return int(10**5000)  # json has no text for it, and nothing reads it

    async def fail() -> None:
        await asyncio.sleep(0.5)
        raise ValueError("stop")

    with pytest.raises(ValueError, match="stop"):
        async with continua.run("slow", key=key, on_failure="undo") as run:
            await asyncio.gather(slow(1), slow(4), fail())
    assert done == [1, 4, -4, -1]
    assert get(server, f"/v1/runs/{run.run_id}")["status"] == "failed"


def test_an_undo_of_one_step_names_the_writes_that_stay(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
    policy: Any,
) -> None:
    policy({"match": "put", "undo": {"tool": "unput", "args": {"n": "{{args.n}}"}}})
    done: list[int] = []

    @continua.tool(step="put-{n}")
    def put(n: int) -> None:
        done.append(n)

    @continua.tool
    def unput(n: int) -> None:
        done.append(-n)

    def attempt() -> None:
        with continua.run("partly", key=key, on_failure="undo") as run:
            put(1)
            put(2)
            runs.append(run.run_id)
            raise KeyboardInterrupt

    runs: list[str] = []
    with pytest.raises(KeyboardInterrupt):
        attempt()
    post(server, f"/v1/runs/{runs[0]}/undo", {"seqs": [2]})
    with pytest.raises(continua.RunEndedError, match="undone: put-2; still there, .*: put-1"):
        attempt()
    assert done == [1, 2, -2]
    assert "began" in get(server, f"/v1/runs/{runs[0]}")["error"]
