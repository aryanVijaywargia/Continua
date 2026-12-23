"""End-to-end tests of continua.run and @continua.tool with a real server: the `continua`
binary at CONTINUA_BIN, SQLite and a CONTINUA_HOME of the test (#606).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import asyncio
import contextlib
import multiprocessing
import os
import re
import signal
import socket
import subprocess
import sys
import threading
import time
import unittest.mock
import uuid
from collections.abc import Coroutine, Iterator
from pathlib import Path
from typing import Any

import httpx
import pytest

import continua
from continua import _run
from tests.local_server import CONTINUA_BIN, free_port, start_server

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")

# Five writes. Each one leaves a line in a file, and the program can die after or in one.
AGENT = """
import os, signal, sys
import continua

effects, key, die_after, die_in, extra = sys.argv[1:6]

def die():
    os.kill(os.getpid(), signal.SIGKILL)

@continua.tool(effect=os.environ.get("EFFECT", "write"))
def act(number, note):
    with open(effects, "a") as file:
        file.write(f"{number}\\n")
    if number == int(die_in):
        die()
    return {"did": number, "note": note}

with continua.run("agent", key=key):
    for number in range(1, 6):
        print(act(number, extra), flush=True)
        if number == int(die_after):
            die()
"""


class CrashError(Exception):
    """Ends the block of a run early, as a crash does: the run stays open."""


@pytest.fixture(scope="module")
def server(tmp_path_factory: pytest.TempPathFactory) -> Iterator[str]:
    port = free_port()
    process = start_server(tmp_path_factory.mktemp("continua") / "home", port)
    yield f"http://127.0.0.1:{port}"
    process.send_signal(signal.SIGINT)
    process.wait(timeout=30)


@pytest.fixture(autouse=True)
def environment(server: str, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("CONTINUA_ENDPOINT", server)
    for name in ("CONTINUA_PROJECT", "CONTINUA_AUTH_TOKEN", "CONTINUA_RUN_ID"):
        monkeypatch.delenv(name, raising=False)


@pytest.fixture
def key() -> str:
    return str(uuid.uuid4())


class Agent:
    """Runs AGENT, and reads what its writes left."""

    def __init__(self, directory: Path, key: str) -> None:
        self.script = directory / "agent.py"
        self.script.write_text(AGENT)
        self.effects = directory / "effects.txt"
        self.key = key

    def command(self, die_after: int = 0, die_in: int = 0, note: str = "") -> list[str]:
        return [
            sys.executable,
            str(self.script),
            *(str(self.effects), self.key, str(die_after), str(die_in), note),
        ]

    def run(self, **options: Any) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            self.command(**options), capture_output=True, text=True, timeout=60, check=False
        )

    def done(self) -> list[int]:
        return [int(line) for line in self.effects.read_text().splitlines()]


@pytest.fixture
def agent(tmp_path: Path, key: str) -> Agent:
    return Agent(tmp_path, key)


def get(server: str, path: str) -> dict[str, Any]:
    response = httpx.get(server + path, timeout=5.0)
    response.raise_for_status()
    body: dict[str, Any] = response.json()
    return body


def post(server: str, path: str, body: dict[str, Any]) -> dict[str, Any]:
    response = httpx.post(server + path, json=body, timeout=5.0)
    assert response.is_success, response.text
    answer: dict[str, Any] = response.json()
    return answer


def put_policy(server: str, base: int, doc: dict[str, Any]) -> None:
    body = {"base_version": base, "doc": doc}
    httpx.put(server + "/v1/policy", json=body, timeout=5.0).raise_for_status()


def run_of(server: str, name: str, key: str) -> dict[str, Any]:
    runs = get(server, "/v1/runs?limit=100")["runs"]
    found = next(run for run in runs if run["name"] == name and run.get("run_key") == key)
    return get(server, f"/v1/runs/{found['id']}")


class Decider(threading.Thread):
    """Decides the next gate that opens in the run, as a user does in the console."""

    def __init__(self, server: str, run_id: str, **decision: Any) -> None:
        super().__init__(daemon=True)
        self.server = server
        self.run_id = run_id
        self.decision = {"decision_id": str(uuid.uuid4()), **decision}
        self.gate: dict[str, Any] = {}
        self.start()

    def run(self) -> None:
        path = f"/v1/gates?status=pending&run_id={self.run_id}"
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            gates = get(self.server, path)["gates"]
            if gates:
                self.gate = gates[0]
                post(self.server, f"/v1/gates/{gates[0]['id']}/decision", self.decision)
                return
            time.sleep(0.05)


def test_a_script_killed_after_step_3_does_not_repeat_its_steps(server: str, agent: Agent) -> None:
    first = agent.run(die_after=3)
    assert first.returncode == -signal.SIGKILL, first.stderr
    assert agent.done() == [1, 2, 3]

    second = agent.run()
    assert second.returncode == 0, second.stderr
    assert agent.done() == [1, 2, 3, 4, 5]
    assert second.stdout.splitlines()[:3] == first.stdout.splitlines()

    run = run_of(server, "agent", agent.key)
    assert run["status"] == "completed"
    assert [step["step_key"] for step in run["steps"]] == [f"act#{n}" for n in range(1, 6)]
    assert [step["attempt"] for step in run["steps"]] == [1] * 5


def test_a_script_killed_in_a_write_asks_before_it_runs_the_write_again(
    server: str, agent: Agent
) -> None:
    assert agent.run(die_in=3).returncode == -signal.SIGKILL
    run = run_of(server, "agent", agent.key)
    decider = Decider(server, run["id"], verdict="supply_result", result={"by": "hand"})
    second = agent.run()
    assert second.returncode == 0, second.stderr
    assert agent.done() == [1, 2, 3, 4, 5]
    assert second.stdout.splitlines()[2] == "{'by': 'hand'}"
    assert decider.gate["kind"] == "in_doubt"
    assert "act#3 waits for your decision" in second.stderr
    assert f"/v1/gates/{decider.gate['id']}/decision" in second.stderr


def test_a_script_killed_in_a_read_runs_the_read_again(
    agent: Agent, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("EFFECT", "read")
    assert agent.run(die_in=3).returncode == -signal.SIGKILL
    second = agent.run()
    assert second.returncode == 0, second.stderr
    assert agent.done() == [1, 2, 3, 3, 4, 5]


def test_a_read_with_other_arguments_runs_on_a_resume(server: str, key: str) -> None:
    done: list[int] = []

    @continua.tool(effect="read")
    def look(page: int) -> str:
        done.append(page)
        return f"page {page}, read {len(done)}"

    with pytest.raises(RuntimeError), continua.run("reader", key=key):
        assert [look(1), look(2)] == ["page 1, read 1", "page 2, read 2"]
        raise RuntimeError("the program breaks off")
    with pytest.raises(RuntimeError), continua.run("reader", key=key):
        assert [look(3), look(2)] == ["page 3, read 3", "page 2, read 2"]
        raise RuntimeError("the program breaks off")
    with continua.run("reader", key=key):
        assert look(3) == "page 3, read 3", "the journal has the new result"
    assert done == [1, 2, 3]
    steps = run_of(server, "reader", key)["steps"]
    assert [step["output"]["value"] for step in steps][-1] == "page 3, read 3"


def test_the_sdk_attaches_as_an_executor(server: str, key: str) -> None:
    with continua.run("attached", key=key) as run:
        executor = get(server, f"/v1/executors/{run.executor_id}")
        assert executor["attached"] is True
        assert executor["kind"] == "sdk"
        assert executor["run_id"] == run.run_id
    assert get(server, f"/v1/executors/{run.executor_id}")["attached"] is False


def test_attempts_in_one_process_without_a_pause(server: str, key: str) -> None:
    done: list[int] = []

    @continua.tool
    def act(number: int) -> int:
        done.append(number)
        return number

    executors = set()
    for attempt in range(1, 21):
        try:
            with continua.run("attempts", key=key) as run:
                executors.add(run.executor_id)
                for number in range(1, attempt + 1):
                    assert act(number) == number
                if attempt < 20:
                    raise ConnectionError("the agent fails after a write")
        except ConnectionError:
            pass
    assert done == list(range(1, 21))
    assert len(executors) == 20
    assert run_of(server, "attempts", key)["status"] == "completed"


async def test_async_attempts_with_gather(server: str, key: str) -> None:
    done: list[str] = []

    @continua.tool(step="refund-{order}")
    async def refund(order: str) -> str:
        await asyncio.sleep(0.01)
        done.append(order)
        return f"refunded {order}"

    orders = [f"o{n}" for n in range(8)]
    for attempt in range(3):
        try:
            async with continua.run("gather", key=key):
                results = await asyncio.gather(*(refund(order) for order in orders))
                assert results == [f"refunded {order}" for order in orders]
                if attempt < 2:
                    raise ConnectionError
        except ConnectionError:
            pass
    assert sorted(done) == orders


@pytest.mark.parametrize("status", ["failed", "completed"])
def test_the_key_of_a_run_that_ended_is_a_clear_error(server: str, key: str, status: str) -> None:
    with pytest.raises(ConnectionError), continua.run("ended", key=key) as run:
        raise ConnectionError
    post(server, f"/v1/runs/{run.run_id}/finish", {"status": status})

    with pytest.raises(continua.RunEndedError) as ended, continua.run("ended", key=key):
        pytest.fail("the block must not run")
    assert ended.value.status == status
    assert (f"continua run --fork {run.run_id}" in str(ended.value)) == (status == "failed")


def test_a_failed_run_goes_on_in_a_fork(server: str, agent: Agent) -> None:
    agent.run(die_after=3)
    source = run_of(server, "agent", agent.key)
    post(server, f"/v1/runs/{source['id']}/finish", {"status": "failed"})
    fork = subprocess.run(
        [CONTINUA_BIN, "run", "--fork", source["id"], "--", *agent.command()],
        env=os.environ | {"PORT": server.rsplit(":", 1)[1]},
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert fork.returncode == 0, fork.stderr
    assert agent.done() == [1, 2, 3, 4, 5]
    forks = get(server, f"/v1/runs?source_run_id={source['id']}")["runs"]
    assert [run["status"] for run in forks] == ["completed"]
    assert len(get(server, f"/v1/runs/{forks[0]['id']}")["steps"]) == 5


def in_doubt(key: str) -> tuple[Any, list[int], str]:
    """Break a write off in the middle, and return the tool, its effects and the run."""
    done: list[int] = []

    @continua.tool
    def act(number: int) -> str:
        done.append(number)
        if len(done) == 1:
            raise KeyboardInterrupt
        return f"ran {number}"

    with pytest.raises(KeyboardInterrupt), continua.run("doubt", key=key) as run:
        act(1)
    return act, done, run.run_id


def test_an_approval_runs_a_write_in_doubt_again(server: str, key: str) -> None:
    act, done, run_id = in_doubt(key)
    decider = Decider(server, run_id, verdict="approve")
    with continua.run("doubt", key=key):
        assert act(1) == "ran 1"
        assert decider.gate["kind"] == "in_doubt"
        assert act(1) == "ran 1", "a second call is a new step"
    assert done == [1, 1, 1]


def test_a_rejected_write_in_doubt_never_runs(server: str, key: str) -> None:
    act, done, run_id = in_doubt(key)
    Decider(server, run_id, verdict="reject", comment="it went through")
    for _ in range(2):  # the second pass gets the rejection at once
        with (
            pytest.raises(continua.GateRejectedError, match="it went through") as rejected,
            continua.run("doubt", key=key),
        ):
            act(1)
        assert rejected.value.comment == "it went through"
    assert done == [1]


def test_the_verdicts_of_a_policy(server: str, key: str) -> None:
    done: list[tuple[str, int]] = []

    @continua.tool
    def pay(amount: int) -> str:
        done.append(("pay", amount))
        return f"paid {amount}"

    @continua.tool
    def wipe(number: int) -> None:
        done.append(("wipe", number))

    rules = [
        {"match": "wipe", "verdict": "deny"},
        {"match": "pay", "verdict": "require_approval"},
    ]
    base = get(server, "/v1/policy")["version"]
    doc = {"servers": {"sdk": {"tools": rules}}}
    put_policy(server, base, doc)
    try:
        with continua.run("policy", key=key) as run:
            with pytest.raises(continua.CallDeniedError, match="the policy in Continua denies it"):
                wipe(1)
            decider = Decider(server, run.run_id, verdict="approve")
            assert pay(5) == "paid 5"
            assert decider.gate["kind"] == "approval"
            Decider(server, run.run_id, verdict="reject", comment="too much")
            with pytest.raises(continua.GateRejectedError, match="too much"):
                pay(500)
    finally:
        put_policy(server, base + 1, {})
    assert done == [("pay", 5)]


@contextlib.contextmanager
def asks_for(server: str, *tools: str, of: str = "sdk") -> Iterator[None]:
    """Let the policy ask for an approval of these tools."""
    rules = [{"match": tool, "verdict": "require_approval"} for tool in tools]
    base = get(server, "/v1/policy")["version"]
    put_policy(server, base, {"servers": {of: {"tools": rules}}})
    try:
        yield
    finally:
        put_policy(server, base + 1, {})


def test_an_approval_with_edits_runs_these(
    server: str, key: str, caplog: pytest.LogCaptureFixture
) -> None:
    ran: list[str] = []

    @continua.tool
    def send(to: str) -> str:
        ran.append(to)
        return f"sent to {to}"

    with asks_for(server, "send"), contextlib.suppress(CrashError):
        with continua.run("edits", key=key) as run:
            Decider(server, run.run_id, verdict="approve", edited_args={"to": "me"})
            assert send("all") == "sent to me"
            raise CrashError
    assert "a person edited them" in caplog.text
    [step] = run_of(server, "edits", key)["steps"]
    assert step["input"]["value"] == {"to": "all"}
    assert step["effective_input"]["value"] == {"to": "me"}

    caplog.clear()
    with continua.run("edits", key=key):
        assert send("all") == "sent to me", "the call of the program has its recorded result"
    assert ran == ["me"]
    assert "arguments that a person edited" in caplog.text


def test_an_edit_of_only_the_type_of_an_argument(server: str, key: str) -> None:
    ran: list[Any] = []

    @continua.tool
    def toggle(on: Any) -> None:
        ran.append(on)

    with asks_for(server, "toggle"), continua.run("toggle", key=key) as run:
        Decider(server, run.run_id, verdict="approve", edited_args={"on": 1})
        toggle(True)  # which is equal to 1 in Python
    assert [type(value) for value in ran] == [int]


def test_an_approval_for_the_run_covers_the_next_equal_call(server: str, key: str) -> None:
    ran: list[int] = []

    @continua.tool
    def pay(amount: int) -> None:
        ran.append(amount)

    with asks_for(server, "pay"), continua.run("scope", key=key) as run:
        Decider(server, run.run_id, verdict="approve", scope="run_tool_args")
        pay(5)
        pay(5)
        other = Decider(server, run.run_id, verdict="reject")
        with pytest.raises(continua.GateRejectedError):
            pay(6)
    assert ran == [5, 5]
    assert other.gate["seq"] == 3, "the second equal call had no gate"


@pytest.mark.parametrize(
    ("decision", "result", "ran"),
    [
        ({"verdict": "use_recorded", "candidate_seq": 1}, "refunded 5", []),
        ({"verdict": "supply_result", "result": "by hand"}, "by hand", []),
        ({"verdict": "approve"}, "refunded 9", [9]),
        ({"verdict": "approve", "edited_args": {"amount": 7}}, "refunded 7", [7]),
        ({"verdict": "go_live"}, "refunded 9", [9]),
        ({"verdict": "reject"}, None, []),
    ],
    ids=lambda value: value["verdict"] if isinstance(value, dict) else "",
)
async def test_decisions_on_a_divergence(
    server: str,
    key: str,
    monkeypatch: pytest.MonkeyPatch,
    decision: dict[str, Any],
    result: str | None,
    ran: list[int],
) -> None:
    done: list[int] = []

    @continua.tool
    async def refund(amount: int) -> str:
        done.append(amount)
        return f"refunded {amount}"

    async with continua.run("source", key=key) as source:
        await refund(5)
    done.clear()

    fork = post(server, f"/v1/runs/{source.run_id}/fork", {})["run"]
    monkeypatch.setenv("CONTINUA_RUN_ID", fork["id"])
    decider = Decider(server, fork["id"], **decision)
    async with continua.run("source", key=key) as run:
        assert run.run_id == fork["id"]
        if result is None:
            with pytest.raises(continua.GateRejectedError):
                await refund(9)
        else:
            assert await refund(9) == result
    assert done == ran
    assert decider.gate["kind"] == "divergence"
    assert get(server, f"/v1/runs/{fork['id']}")["status"] == "inactive", "its launcher ends it"


def test_values_come_back_as_they_were(server: str, key: str) -> None:
    values = [None, True, 1, 1.0, 1e300, -0.5, 2**70, "é\u0000\n😀", [[], {}], {"b": 1, "a": [2]}]
    ran = []

    @continua.tool
    def echo(value: Any) -> Any:
        ran.append(value)
        return value

    for _ in range(2):
        with pytest.raises(ConnectionError), continua.run("values", key=key):
            results = [echo(value) for value in values]
            assert [repr(result) for result in results] == [repr(value) for value in values]
            raise ConnectionError
    assert len(ran) == len(values)


def test_a_recorded_error_comes_back(server: str, key: str) -> None:
    calls = []

    @continua.tool
    def pay(amount: int) -> None:
        calls.append(amount)
        raise ValueError(f"no money for {amount}")

    for replayed in (False, True, True):
        with (
            pytest.raises(continua.ToolError) as raised,
            continua.run("errors", key=key),
        ):
            pay(3)
        assert (raised.value.type, raised.value.message) == ("ValueError", "no money for 3")
        assert raised.value.replayed is replayed
    assert calls == [3]


def test_two_processes_do_not_work_on_one_run(
    server: str, tmp_path: Path, key: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(_run, "_DETACH_WAIT", 0.3)
    script = tmp_path / "slow.py"
    script.write_text(
        "import sys, continua\n"
        "@continua.tool\n"
        "def act():\n"
        "    print('in the tool', flush=True)\n"
        "    sys.stdin.read()\n"
        f"with continua.run('busy', key='{key}'):\n"
        "    act()\n"
    )
    other = subprocess.Popen(
        [sys.executable, str(script)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True
    )
    assert other.stdout is not None
    assert other.stdout.readline() == "in the tool\n"
    with pytest.raises(continua.RunBusyError), continua.run("busy", key=key):
        pytest.fail("the block must not run")
    other.communicate("")
    assert other.returncode == 0


def test_processes_that_start_together_run_a_write_once(tmp_path: Path, key: str) -> None:
    script = tmp_path / "together.py"
    script.write_text(
        "import sys, continua\n"
        "@continua.tool\n"
        "def act():\n"
        "    print('ran', flush=True)\n"
        "    sys.stdin.read()\n"
        "sys.stdin.readline()\n"
        f"with continua.run('together', key='{key}'):\n"
        "    act()\n"
    )
    pipe = subprocess.PIPE
    processes = [
        subprocess.Popen(
            [sys.executable, str(script)], stdin=pipe, stdout=pipe, stderr=pipe, text=True
        )
        for _ in range(3)
    ]
    for process in processes:
        assert process.stdin is not None
        process.stdin.write("go\n")
        process.stdin.flush()
    # The tool of the one that goes on runs until its input ends. The others end before.
    deadline = time.monotonic() + 30
    while sum(process.poll() is None for process in processes) > 1:
        assert time.monotonic() < deadline, "two processes work on the run"
        time.sleep(0.02)
    outputs = [process.communicate(timeout=60) for process in processes]
    assert sum(out.count("ran") for out, _ in outputs) == 1, outputs
    for process, (out, error) in zip(processes, outputs, strict=True):
        assert (process.returncode == 0) == ("ran" in out), error
        assert out or "RunBusyError" in error, error


# Six writes, each one long enough for a restart of the server in it.
SLOW_AGENT = """
import sys, time
import continua

effects, key, who = sys.argv[1:]

@continua.tool
def act(number):
    with open(effects, "a") as file:
        file.write(f"{who} {number}\\n")
    time.sleep(0.6)

with continua.run("slow", key=key):
    for number in range(6):
        act(number)
"""


@pytest.mark.parametrize("second_starts", ["while the server is down", "after the restart"])
def test_a_restart_does_not_let_two_processes_work_on_a_run(
    tmp_path: Path, key: str, monkeypatch: pytest.MonkeyPatch, second_starts: str
) -> None:
    """The first process loses its attachment, and the server does not know whether it lives."""
    home, port = tmp_path / "home", free_port()
    monkeypatch.setenv("CONTINUA_ENDPOINT", f"http://127.0.0.1:{port}")
    script, effects = tmp_path / "slow.py", tmp_path / "effects.txt"
    script.write_text(SLOW_AGENT)

    def start(who: str) -> subprocess.Popen[str]:
        command = [sys.executable, str(script), str(effects), key, who]
        return subprocess.Popen(command, stderr=subprocess.PIPE, text=True)

    server = start_server(home, port)
    try:
        first = start("first")
        while not effects.exists():
            assert first.poll() is None
            time.sleep(0.01)
        server.kill()
        server.wait()
        time.sleep(1.5)  # the first process waits longer before each attempt to attach again
        if second_starts == "while the server is down":
            second = start("second")
            time.sleep(0.5)
            server = start_server(home, port)
        else:
            server = start_server(home, port)
            second = start("second")
        errors = [process.communicate(timeout=60)[1] for process in (first, second)]
    finally:
        server.kill()
        server.wait()
    numbers = [line.split()[1] for line in effects.read_text().splitlines()]
    assert len(numbers) == len(set(numbers)), (numbers, errors)
    ended = [process.returncode == 0 for process in (first, second)]
    assert ended.count(True) == 1, errors
    # The later one waits for some seconds, and the other can finish the run in them.
    assert re.search("RunBusyError|RunEndedError", errors[ended.index(False)]), errors
    assert numbers == [str(number) for number in range(6)]


def test_a_run_after_a_crash_does_not_wait(server: str, agent: Agent) -> None:
    waits = []
    for die_after in range(1, 5):
        assert agent.run(die_after=die_after).returncode == -signal.SIGKILL
        started = time.monotonic()
        with contextlib.suppress(ConnectionError), continua.run("agent", key=agent.key):
            waits.append(time.monotonic() - started)
            raise ConnectionError
    assert max(waits) < 1.0, waits
    assert agent.done() == [1, 2, 3, 4]


def test_two_keys_under_one_continua_run(server: str, tmp_path: Path, key: str) -> None:
    script = tmp_path / "ticket.py"
    script.write_text(
        "import sys, continua\n"
        "@continua.tool\n"
        "def refund(order):\n"
        "    return f'refunded {order}'\n"
        "with continua.run('refund-agent', key=sys.argv[1]):\n"
        "    print(refund(sys.argv[2]))\n"
    )

    def launch(*tickets: tuple[str, str]) -> subprocess.CompletedProcess[str]:
        lines = [f"{sys.executable} {script} {ticket} {order}" for ticket, order in tickets]
        return subprocess.run(
            [CONTINUA_BIN, "run", "--", "sh", "-c", "; ".join(lines)],
            env=os.environ | {"PORT": server.rsplit(":", 1)[1]},
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )

    two = launch((f"{key}-1", "order-1"), (f"{key}-2", "order-2"))
    assert two.stdout.splitlines() == ["refunded order-1"], "no result of another ticket"
    assert "RunBusyError" in two.stderr
    assert "Start `continua run` once for each key" in two.stderr
    again = launch((f"{key}-1", "order-1"), (f"{key}-1", "order-1"))
    assert again.stdout.splitlines() == ["refunded order-1"] * 2


@pytest.mark.parametrize("method", multiprocessing.get_all_start_methods())
def test_a_tool_in_a_worker_process_does_not_run(tmp_path: Path, key: str, method: str) -> None:
    script, effects = tmp_path / "spawn.py", tmp_path / "effects.txt"
    script.write_text(
        "import multiprocessing, sys\n"
        "from concurrent.futures import ProcessPoolExecutor\n"
        "import continua\n"
        "@continua.tool\n"
        "def act():\n"
        f"    open({str(effects)!r}, 'a').write('ran')\n"
        "def own_run():\n"
        f"    with continua.run('child', key={key!r}):\n"
        "        act()\n"
        "if __name__ == '__main__':\n"
        f"    context = multiprocessing.get_context({method!r})\n"
        f"    with continua.run('parent', key={key!r}):\n"
        "        with ProcessPoolExecutor(1, mp_context=context) as pool:\n"
        "            print(pool.submit(act).exception())\n"
        "            pool.submit(own_run).result()\n"
    )
    done = subprocess.run(
        [sys.executable, "-W", "ignore", str(script)],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert done.returncode == 0, done.stderr
    assert "did not run" in done.stdout
    assert effects.read_text() == "ran", "only in the run of the worker"


def test_a_resume_does_not_mix_nested_and_other_calls(server: str, key: str) -> None:
    ran: list[str] = []

    @continua.tool
    def charge(amount: int) -> int:
        ran.append(f"charge {amount}")
        return amount

    @continua.tool
    def bundle() -> int:
        ran.append("bundle")
        charge(5)
        if ran.count("bundle") == 1 and breaks:
            raise KeyboardInterrupt
        return 1

    def body() -> None:
        with continua.run("nested", key=key) as run:
            run_ids.append(run.run_id)
            bundle()
            if len(run_ids) == 2:
                raise ConnectionError
            charge(5)

    run_ids: list[str] = []
    breaks = True
    with pytest.raises(KeyboardInterrupt):
        body()
    decider = Decider(server, run_ids[0], verdict="approve")
    with pytest.raises(ConnectionError):
        body()
    assert decider.gate["kind"] == "in_doubt"
    body()
    assert ran == ["bundle", "charge 5", "bundle", "charge 5"]

    # A fork serves the outer call, and nothing makes the nested one: a new write still runs.
    fork = post(server, f"/v1/runs/{run_ids[0]}/fork", {})["run"]
    with pytest.MonkeyPatch.context() as launched:
        launched.setenv("CONTINUA_RUN_ID", fork["id"])
        with continua.run("nested", key=key):
            bundle()
            charge(5)
            assert len(ran) == 4
            charge(6)
    assert ran[4:] == ["charge 6"]


class Slow:
    """Holds one request up: before the server gets it, or before the program gets the answer."""

    def __init__(self, monkeypatch: pytest.MonkeyPatch) -> None:
        self.end = ""
        self.when = ""
        send = httpx.AsyncHTTPTransport.handle_async_request

        async def handle(transport: Any, request: httpx.Request) -> httpx.Response:
            holds = bool(self.end) and request.url.path.endswith(self.end)
            if holds:
                self.end = ""
            if holds and self.when == "before":
                await asyncio.sleep(60)
            response = await send(transport, request)
            if holds:
                await asyncio.sleep(60)
            return response

        monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", handle)

    def next(self, end: str, when: str) -> None:
        self.end, self.when = end, when


@pytest.fixture
def slow(monkeypatch: pytest.MonkeyPatch) -> Slow:
    return Slow(monkeypatch)


@pytest.mark.parametrize("when", ["before", "after"])
@pytest.mark.parametrize("raises", [False, True])
async def test_a_cancel_while_the_result_is_on_its_way(
    server: str, key: str, slow: Slow, when: str, raises: bool
) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if raises:
            raise ValueError("no money")
        return f"paid {len(ran)}"

    async def outcome() -> str:
        try:
            return await charge(5)
        except continua.ToolError as error:
            return error.message

    async with continua.run("cancel", key=key):
        slow.next(":complete", when)
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(5), 0.3)
        first, second = await outcome(), await outcome()
    assert ran == [5, 5], "the second call gets the result of the first one, and the third runs"
    assert (first, second) == (("no money",) * 2 if raises else ("paid 1", "paid 2"))


@pytest.mark.parametrize("when", ["before", "after"])
@pytest.mark.parametrize("raises", [False, True])
async def test_a_cancel_while_a_recorded_result_is_on_its_way(
    server: str, key: str, slow: Slow, when: str, raises: bool
) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if raises:
            raise ValueError("no money")
        return "paid"

    with contextlib.suppress(continua.ToolError, ConnectionError):
        async with continua.run("cancel", key=key):
            await charge(5)
            raise ConnectionError
    async with continua.run("cancel", key=key):
        slow.next(":begin", when)
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(5), 0.3)
        with contextlib.suppress(continua.ToolError):
            await charge(5)
        assert ran == [5], "the program did not get the recorded result before"
        with contextlib.suppress(continua.ToolError):
            await charge(5)
        assert ran == [5, 5]


async def test_a_cancel_while_the_begin_of_a_new_call_is_on_its_way(
    server: str, key: str, slow: Slow
) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> int:
        ran.append(amount)
        return amount

    for when in ("before", "after"):
        async with continua.run("cancel", key=key + when) as run:
            slow.next(":begin", when)
            with pytest.raises(asyncio.TimeoutError):
                await asyncio.wait_for(charge(5), 0.3)
            assert await charge(5) == 5
        steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
        assert [step["status"] for step in steps] == ["abandoned", "completed"]
    assert ran == [5, 5]


async def test_a_cancel_while_a_supplied_result_is_on_its_way(
    server: str, key: str, slow: Slow
) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return "paid"

    async with continua.run("cancel", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(5), 0.3)
        slow.next(":claim", "after")
        waiting = asyncio.create_task(charge(5))
        decider = Decider(server, run.run_id, verdict="supply_result", result="by hand")
        while decider.is_alive() or slow.end:
            await asyncio.sleep(0.02)
        await asyncio.sleep(0.5)
        waiting.cancel()
        with pytest.raises(asyncio.CancelledError):
            await waiting
        assert await charge(5) == "by hand"
        assert ran == [5]
        assert await charge(5) == "paid"
    assert ran == [5, 5]


def test_a_result_that_the_server_got_after_the_program_gave_up(
    tmp_path: Path, key: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    home, port = tmp_path / "home", free_port()
    monkeypatch.setenv("CONTINUA_ENDPOINT", f"http://127.0.0.1:{port}")
    server = start_server(home, port)
    ran: list[int] = []

    @continua.tool
    def charge(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            server.kill()
            server.wait()
        return f"paid {len(ran)}"

    try:
        with continua.run("late", key=key, timeout=1.0) as run:
            with pytest.raises(continua.ResultNotRecordedError):
                charge(5)
            server = start_server(home, port)
            started_pass = run._entered()
            started_pass.journal.timeout = 30.0
            assert [charge(5), charge(5)] == ["paid 1", "paid 2"]
        assert ran == [5, 5]
    finally:
        server.kill()
        server.wait()


def test_a_result_that_comes_without_an_attachment(server: str, key: str) -> None:
    """The step is in doubt when its result comes, and the program gets the result."""
    ran: list[int] = []

    @continua.tool
    def tick() -> int:
        ran.append(len(ran) + 1)
        if len(ran) == 1:
            attachment = run._entered()._attachment
            assert attachment is not None
            attachment.executor["run_id"] = str(uuid.uuid4())  # it cannot attach again
            assert attachment._socket is not None
            attachment._socket.shutdown(socket.SHUT_RDWR)
            while get(server, f"/v1/runs/{run.run_id}")["steps"][0]["status"] != "in_doubt":
                time.sleep(0.01)
            attachment.executor["run_id"] = run.run_id
        return ran[-1]

    with continua.run("tick", key=key) as run:
        assert [tick(), tick(), tick()] == [1, 2, 3]
    assert ran == [1, 2, 3]
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [(step["step_key"], step["status"]) for step in steps] == [
        *(("tick#1", "completed"), ("tick#2", "completed"), ("tick#3", "completed")),
    ]


async def test_an_outer_call_that_runs_again_in_the_same_pass(server: str, key: str) -> None:
    ran: list[str] = []

    @continua.tool
    async def notify(text: str) -> str:
        ran.append(text)
        return text

    @continua.tool
    async def refund() -> str:
        ran.append("refund")
        await notify("start")
        if ran.count("refund") == 1:
            await asyncio.sleep(60)
        return await notify("end")

    async with continua.run("outer", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(refund(), 0.5)
        Decider(server, run.run_id, verdict="approve")
        assert await refund() == "end"
    assert ran == ["refund", "start", "refund", "end"]
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [step["step_key"] for step in steps] == [
        *("refund#1", "refund#1 > notify#1", "refund#1 > notify#2"),
    ]


async def approve_and_cancel(
    server: str, run_id: str, slow: Slow, call: Coroutine[Any, Any, Any]
) -> None:
    """Approve the call, which waits for a decision, and cancel it while the answer of its claim
    is on the way."""
    slow.next(":claim", "after")
    waiting = asyncio.create_task(call)
    Decider(server, run_id, verdict="approve")
    deadline = time.monotonic() + 20
    while all(step["attempt"] == 1 for step in get(server, f"/v1/runs/{run_id}")["steps"]):
        assert time.monotonic() < deadline
        await asyncio.sleep(0.02)
    waiting.cancel()
    with pytest.raises(asyncio.CancelledError):
        await waiting


@pytest.mark.parametrize("new_pass", [False, True])
async def test_a_cancel_while_an_approval_is_on_its_way(
    server: str, key: str, slow: Slow, new_pass: bool
) -> None:
    """The approved call did not run, and the call before it may have, so the user decides again."""
    ran: list[str] = []

    @continua.tool
    async def notify(text: str) -> str:
        ran.append(text)
        return text

    @continua.tool
    async def refund() -> str:
        await notify("start")
        if ran.count("refund") == 0:
            ran.append("refund")
            await asyncio.sleep(60)
        ran.append("refund")
        return f"refund {ran.count('refund')}"

    async def again(run_id: str) -> None:
        decider = Decider(server, run_id, verdict="approve")
        assert await refund() == "refund 2"
        assert decider.gate["kind"] == "in_doubt"
        assert ran == ["start", "refund", "refund"], "the nested write has its result"

    with contextlib.suppress(ConnectionError):
        async with continua.run("claim", key=key) as run:
            with pytest.raises(asyncio.TimeoutError):
                await asyncio.wait_for(refund(), 0.5)
            await approve_and_cancel(server, run.run_id, slow, refund())
            if new_pass:
                raise ConnectionError
            await again(run.run_id)
    if new_pass:
        async with continua.run("claim", key=key) as run:
            await again(run.run_id)
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [(step["step_key"], step["status"], step["attempt"]) for step in steps] == [
        ("refund#1", "completed", 3),
        ("refund#1 > notify#1", "completed", 1),
    ]


@pytest.mark.parametrize("arrived", [False, True])
async def test_the_number_after_an_approval_that_was_not_used(
    server: str, key: str, slow: Slow, monkeypatch: pytest.MonkeyPatch, arrived: bool
) -> None:
    """``arrived``: an interrupt comes after the approval arrived, and before the tool runs."""
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return f"paid {amount}"

    with pytest.raises(asyncio.TimeoutError):
        async with continua.run("number", key=key):
            await asyncio.wait_for(charge(1), 0.3)
    async with continua.run("number", key=key) as run:
        if arrived:
            Decider(server, run.run_id, verdict="approve")
            with monkeypatch.context() as patch:
                patch.setattr("continua._run.Execute", unittest.mock.Mock(side_effect=EOFError))
                with pytest.raises(EOFError):
                    await charge(1)
        else:
            await approve_and_cancel(server, run.run_id, slow, charge(1))
        Decider(server, run.run_id, verdict="approve")
        assert [await charge(1), await charge(2)] == ["paid 1", "paid 2"]
    assert ran == [1, 1, 2]
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [step["occurrence"] for step in steps] == [1, 2]


async def test_a_cancelled_wait_for_a_decision_loses_no_write(server: str, key: str) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return f"paid {len(ran)}"

    with pytest.raises(ConnectionError):
        async with continua.run("wait", key=key):
            with pytest.raises(asyncio.TimeoutError):
                await asyncio.wait_for(charge(5), 0.3)
            raise ConnectionError
    async with continua.run("wait", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(5), 0.3)  # nobody decides yet
        Decider(server, run.run_id, verdict="approve")
        assert await charge(5) == "paid 2"
        assert await charge(5) == "paid 3", "a new call, not the result of the one before"
    assert ran == [5, 5, 5]


async def test_a_call_does_not_take_the_decision_on_another_one(server: str, key: str) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return f"paid {amount}"

    async with continua.run("other", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(1), 0.3)
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(1), 0.3)  # opens the gate
        Decider(server, run.run_id, verdict="supply_result", result="paid 1").join()
        for _ in range(2):
            with pytest.raises(continua.CallDeniedError, match="Make the earlier call again"):
                await charge(2)
        assert await charge(1) == "paid 1"
        assert await charge(2) == "paid 2"
    assert ran == [1, 2]


def test_a_resume_with_other_arguments_says_so(
    server: str, key: str, caplog: pytest.LogCaptureFixture
) -> None:
    act, done, run_id = in_doubt(key)
    Decider(server, run_id, verdict="approve")
    with continua.run("doubt", key=key):
        assert act(2) == "ran 1", "a step is its name and number"
        with pytest.raises(continua.CallDeniedError, match="got the recorded outcome of this call"):
            act(1)  # the call of the step, which ran
    assert done == [1, 1]
    assert "act#1 had other arguments than it has now" in caplog.text


async def test_the_call_of_a_step_gets_its_decision(server: str, key: str) -> None:
    ran: list[int] = []

    @continua.tool
    async def charge(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return f"paid {amount}"

    async with continua.run("own", key=key, timeout=5) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(charge(1), 0.3)
        with pytest.raises(continua.CallDeniedError):
            await charge(2)
        Decider(server, run.run_id, verdict="supply_result", result="paid 1")
        assert [await charge(amount) for amount in (1, 2, 1)] == ["paid 1", "paid 2", "paid 1"]
    assert ran == [1, 2, 1]


async def test_a_read_does_not_call_a_write(server: str, key: str) -> None:
    """A read runs again after a fault. Then the write would have to run again too, or not."""
    ran: list[str] = []

    @continua.tool
    async def log() -> None:
        ran.append("log")

    @continua.tool(effect="read")
    async def look() -> str:
        ran.append("look")
        return "seen"

    @continua.tool(effect="read")
    async def poll(writes: bool) -> str:
        seen = await look()
        if writes:
            await log()
        return seen

    @continua.tool
    async def outer(writes: bool) -> str:
        return await poll(writes)

    async with continua.run("read", key=key):
        assert await poll(False) == await outer(False) == "seen"
        for call in (poll, outer):
            with pytest.raises(continua.ToolError, match="called the write 'log', which did not"):
                await call(True)
        await log()
    assert ran == ["look", "look", "look", "look", "log"]


@pytest.mark.parametrize("cancels", [False, True])
async def test_a_broken_read_keeps_its_number_for_the_same_read(
    server: str, key: str, cancels: bool, caplog: pytest.LogCaptureFixture
) -> None:
    """A resume makes the read once, so the calls after it need the same numbers in both passes."""
    ran: list[str] = []

    @continua.tool(effect="read")
    async def check(order: str) -> str:
        ran.append(order)
        if ran == ["a"]:
            if cancels:
                await asyncio.sleep(60)
            raise LookupError(order)
        return f"{order} {len(ran)}"

    with pytest.raises(ConnectionError):
        async with continua.run("reads", key=key):
            with pytest.raises((asyncio.TimeoutError, continua.ToolError)):
                await asyncio.wait_for(check("a"), 0.5)
            assert [await check(order) for order in "bac"] == ["b 2", "a 3", "c 4"]
            raise ConnectionError
    async with continua.run("reads", key=key) as run:
        assert [await check(order) for order in "abc"] == ["a 3", "b 2", "c 4"]
    assert "other arguments" not in caplog.text
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [step["occurrence"] for step in steps] == [1, 2, 1, 3]


@pytest.mark.parametrize("late", [False, True])
async def test_a_nested_write_that_ends_after_its_outer_call(
    server: str, key: str, late: bool
) -> None:
    """``late``: the write ends when the outer call runs again already."""
    ran: list[str] = []
    tasks: list[asyncio.Task[str]] = []
    ends = asyncio.Event()

    @continua.tool
    async def act() -> str:
        ran.append("act")
        await ends.wait()
        return f"act {len(ran)}"

    @continua.tool
    async def outer() -> str:
        if not tasks:
            tasks.append(asyncio.create_task(act()))
            await asyncio.sleep(60)
        ends.set()
        await tasks[0]
        return await act()

    async with continua.run("late", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(outer(), 0.3)
        assert ran == ["act"]
        if not late:
            ends.set()
            await tasks[0]
        Decider(server, run.run_id, verdict="approve")
        assert await outer() == "act 1"
    assert ran == ["act"]


async def test_a_poll_in_a_read_sees_the_new_answer(server: str, key: str) -> None:
    polls: list[str] = []

    @continua.tool(effect="read")
    async def status() -> str:
        polls.append("status")
        return "ready" if len(polls) == 3 else "pending"

    @continua.tool(effect="read")
    async def ready() -> str:
        if (now := await status()) != "ready":
            raise LookupError(now)
        return now

    async with continua.run("poll", key=key):
        for _ in range(2):
            with pytest.raises(continua.ToolError, match="pending"):
                await ready()
        assert await ready() == "ready"


async def test_a_lost_begin_keeps_the_decision_for_its_call(
    server: str, key: str, slow: Slow
) -> None:
    ran: list[int] = []

    @continua.tool
    async def refund(amount: int) -> str:
        ran.append(amount)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return f"paid {amount}"

    with pytest.raises(asyncio.TimeoutError):
        async with continua.run("lost", key=key):
            await asyncio.wait_for(refund(1), 0.3)
    async with continua.run("lost", key=key) as run:
        slow.next(":begin", "after")
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(refund(1), 0.3)
        with pytest.raises(continua.CallDeniedError, match="Make the earlier call again"):
            await asyncio.wait_for(refund(2), 10)
        Decider(server, run.run_id, verdict="supply_result", result="paid 1")
        assert [await refund(1), await refund(2)] == ["paid 1", "paid 2"]
    assert ran == [1, 2]


@pytest.mark.parametrize("large", [False, True])
async def test_large_other_arguments_are_told_apart(
    server: str, key: str, large: bool, caplog: pytest.LogCaptureFixture
) -> None:
    """The gate has a large value only by its hash."""
    ran: list[str] = []
    a, b = ("a" * 50_000, "b" * 50_000) if large else ("a", "b")

    @continua.tool
    async def send(text: str) -> int:
        ran.append(text[0])
        if len(ran) == 1:
            await asyncio.sleep(60)
        return len(ran)

    with pytest.raises(asyncio.TimeoutError):
        async with continua.run("large", key=key):
            await asyncio.wait_for(send(a), 0.3)
    warning = "had other arguments than it has now"
    async with continua.run("large", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(send(a), 0.5)
        assert warning not in caplog.text
        with pytest.raises(continua.CallDeniedError, match="Make the earlier call again"):
            await asyncio.wait_for(send(b), 10)
        Decider(server, run.run_id, verdict="supply_result", result=1)
        assert await send(a) == 1


@pytest.mark.parametrize("verdict", ["supply_result", "approve"])
async def test_a_claim_that_arrives_just_before_the_next_begin(
    server: str, key: str, monkeypatch: pytest.MonkeyPatch, verdict: str
) -> None:
    """The program cancelled the claim, and the server gives it the decision all the same."""
    ran: list[int] = []
    claims: list[httpx.Request] = []
    begins = 0
    send = httpx.AsyncHTTPTransport.handle_async_request

    async def handle(transport: Any, request: httpx.Request) -> httpx.Response:
        nonlocal begins
        if request.url.path.endswith(":claim") and not claims:
            claims.append(request)
            await asyncio.sleep(60)
        if claims and request.url.path.endswith("calls:begin"):
            begins += 1
            if begins == 2:  # the first one settles the cancelled call
                decision = {"result": "paid"} if verdict == "supply_result" else {}
                Decider(server, run.run_id, verdict=verdict, **decision).join()
                claim = claims[0]
                answer = httpx.post(str(claim.url), content=claim.content, headers=claim.headers)
                assert answer.json()["action"] in ("replay", "execute")
        return await send(transport, request)

    @continua.tool
    async def pay() -> str:
        ran.append(1)
        if len(ran) == 1:
            await asyncio.sleep(60)
        return f"paid {len(ran)}"

    async with continua.run("claim", key=key) as run:
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(pay(), 0.3)
        monkeypatch.setattr(httpx.AsyncHTTPTransport, "handle_async_request", handle)
        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(pay(), 0.3)
        if verdict == "supply_result":
            assert await pay() == "paid"
            assert ran == [1]
        else:
            third = asyncio.create_task(pay())
            while begins < 2:
                await asyncio.sleep(0.02)
            await asyncio.sleep(0.3)
            assert ran == [1], "the approval is used up, so the user decides again"
            Decider(server, run.run_id, verdict="approve")
            assert await third == "paid 2"


@pytest.mark.parametrize("when", ["before", "after"])
@pytest.mark.parametrize("effect", ["read", "write"])
async def test_a_call_that_is_given_up_before_it_runs_keeps_its_number(
    server: str, key: str, slow: Slow, when: str, effect: Any
) -> None:
    """A resume makes that call, so the calls after it need the same numbers in both passes."""
    ran: list[str] = []

    @continua.tool(effect=effect)
    async def check(order: str) -> str:
        ran.append(order)
        return order

    with pytest.raises(ConnectionError):
        async with continua.run("gives-up", key=key):
            slow.next(":begin", when)
            with pytest.raises(asyncio.TimeoutError):
                await asyncio.wait_for(check("a"), 0.3)
            assert await check("b") == "b"
            raise ConnectionError
    async with continua.run("gives-up", key=key) as run:
        assert [await check(order) for order in "aba"] == ["a", "b", "a"]
    assert ran == ["b", "a", "a"]
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [step["occurrence"] for step in steps] == [1, 2, 1, 3], "the first one did not run"


def test_a_read_that_raised_runs_again(server: str, key: str) -> None:
    found: list[str] = []

    @continua.tool(effect="read")
    def look() -> str:
        found.append("look")
        if found.count("look") < 4:
            raise LookupError("not there yet")
        return "there"

    @continua.tool
    def act(number: int) -> int:
        found.append(f"act {number}")
        return number

    for _ in range(2):
        with (
            pytest.raises(continua.ToolError, match="not there yet"),
            continua.run("read", key=key),
        ):
            act(1)
            look()
    assert found == ["act 1", "look", "look"]
    for _ in range(2):
        with pytest.raises(ConnectionError), continua.run("read", key=key) as run:
            act(1)
            while True:  # also in one pass
                try:
                    assert look() == "there"
                    break
                except continua.ToolError:
                    pass
            raise ConnectionError
    assert found == ["act 1", "look", "look", "look", "look"]
    steps = get(server, f"/v1/runs/{run.run_id}")["steps"]
    assert [step["is_error"] for step in steps] == [False, True, True, True, False]


def test_a_write_that_raised_runs_again_in_a_fork(server: str, tmp_path: Path, key: str) -> None:
    script, effects = tmp_path / "pay.py", tmp_path / "effects.txt"
    script.write_text(
        "import os, sys, continua\n"
        "def left(text):\n"
        f"    open({str(effects)!r}, 'a').write(text + ' ')\n"
        "@continua.tool\n"
        "def reserve():\n"
        "    left('reserve')\n"
        "@continua.tool\n"
        "def pay():\n"
        "    left('pay')\n"
        "    if 'CARD' not in os.environ:\n"
        "        raise ValueError('no card')\n"
        f"with continua.run('pay', key={key!r}):\n"
        "    reserve()\n"
        "    pay()\n"
    )
    program = [sys.executable, str(script)]

    def go(command: list[str], **more: str) -> subprocess.CompletedProcess[str]:
        env = os.environ | {"PORT": server.rsplit(":", 1)[1]} | more
        return subprocess.run(
            command, env=env, capture_output=True, text=True, timeout=60, check=False
        )

    assert "no card" in go(program).stderr
    failed = go(program, CARD="yes")
    assert effects.read_text() == "reserve pay ", "the error of a write is its outcome"
    advice = re.search(r"continua (run --fork \S+ --through 1) -- COMMAND", failed.stderr)
    assert advice, failed.stderr
    fork = go([CONTINUA_BIN, *advice[1].split(), "--", *program], CARD="yes")
    assert fork.returncode == 0, fork.stderr
    assert effects.read_text() == "reserve pay pay "


def test_the_server_restarts_while_a_tool_runs(
    tmp_path: Path, key: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    home, port = tmp_path / "home", free_port()
    endpoint = f"http://127.0.0.1:{port}"
    monkeypatch.setenv("CONTINUA_ENDPOINT", endpoint)
    server = start_server(home, port)
    done = []

    @continua.tool
    def restart(number: int) -> int:
        nonlocal server
        done.append(number)
        server.kill()
        server.wait()
        server = start_server(home, port)
        return number

    @continua.tool
    def stop() -> None:
        server.kill()
        server.wait()

    try:
        for _ in range(2):
            with pytest.raises(ConnectionError), continua.run("restart", key=key):
                assert [restart(1), restart(2)] == [1, 2]
                raise ConnectionError
        assert done == [1, 2]

        with (
            pytest.raises(continua.ResultNotRecordedError),
            continua.run("restart", key=key, timeout=0.5),
        ):
            stop()
        with pytest.raises(continua.NetworkError), continua.run("r", key=key, timeout=0.5):
            pytest.fail("the block must not run without a server")
    finally:
        server.kill()
        server.wait()
