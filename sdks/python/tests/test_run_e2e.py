"""End-to-end tests of continua.run and @continua.tool with a real server: the `continua`
binary at CONTINUA_BIN, SQLite and a CONTINUA_HOME of the test (#606).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import asyncio
import os
import signal
import subprocess
import sys
import threading
import time
import uuid
from collections.abc import Iterator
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
    assert get(server, f"/v1/runs/{fork['id']}")["status"] == "open", "its launcher ends it"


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
    time.sleep(3)  # the tool of the one that goes on runs until its input ends
    outputs = [process.communicate(timeout=60) for process in processes]
    assert sum(out.count("ran") for out, _ in outputs) <= 1, outputs
    for process, (out, error) in zip(processes, outputs, strict=True):
        assert (process.returncode == 0) == ("ran" in out), error
        assert out or "RunBusyError" in error, error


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
