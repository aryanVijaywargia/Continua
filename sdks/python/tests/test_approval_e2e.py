"""End-to-end tests of approvals in the SDK that outlive the program, with a real server (#609).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import asyncio
import contextvars
import signal
import subprocess
import sys
import time
from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

import pytest

import continua
from tests.local_server import CONTINUA_BIN
from tests.test_run_e2e import (  # noqa: F401
    environment,
    get,
    key,
    post,
    put_policy,
    run_of,
    server,
)

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")

# Each call of a tool leaves a line in a file. The policy asks for an approval of pay.
AGENT = """
import sys
import continua

effects, key, amount = sys.argv[1:4]

def note(line):
    with open(effects, "a") as file:
        file.write(line + "\\n")

@continua.tool
def book(room):
    note(f"book {room}")

@continua.tool
def pay(amount):
    note(f"pay {amount}")
    return "paid"

@continua.tool
def mail():
    note("mail")

with continua.run("travel", key=key):
    book("1")
    print(pay(int(amount)), flush=True)
    mail()
    print(pay(int(amount)) if "twice" in sys.argv else "", flush=True)
"""


@pytest.fixture(autouse=True)
def policy(server: str) -> Iterator[None]:  # noqa: F811
    rules = [
        {"match": "pay", "verdict": "require_approval"},
        {"match": "hold", "undo": {"tool": "unhold", "args": {}}},
    ]
    base = get(server, "/v1/policy")["version"]
    put_policy(server, base, {"servers": {"sdk": {"tools": rules}}})
    yield
    put_policy(server, base + 1, {})


class Agent:
    """Runs AGENT, and reads what it did."""

    def __init__(self, directory: Path, key: str) -> None:  # noqa: F811
        self.directory = directory
        (directory / "agent.py").write_text(AGENT)
        self.effects = directory / "effects.txt"
        self.key = key

    def start(self, amount: int = 50, *options: str) -> subprocess.Popen[str]:
        return subprocess.Popen(
            [sys.executable, "agent.py", str(self.effects), self.key, str(amount), *options],
            cwd=self.directory,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )

    def run(self, amount: int = 50, *options: str) -> tuple[int, str]:
        process = self.start(amount, *options)
        try:
            _, errors = process.communicate(timeout=30)
        finally:
            process.kill()
        return process.returncode, errors

    def killed_at_the_gate(self, server: str, after: int = 0) -> dict[str, Any]:  # noqa: F811
        """Run the program until it waits for the approval, and kill it there."""
        process = self.start()
        try:
            gate = pending_gate(server, "travel", self.key, after)
        finally:
            process.kill()
            process.communicate()
        assert process.returncode == -signal.SIGKILL
        assert gate["kind"] == "approval"
        return gate

    def done(self) -> list[str]:
        return self.effects.read_text().splitlines()


@pytest.fixture
def agent(tmp_path: Path, key: str) -> Agent:  # noqa: F811
    return Agent(tmp_path, key)


def pending_gate(server: str, name: str, key: str, after: int = 0) -> dict[str, Any]:  # noqa: F811
    """Wait for a gate of the run. A pass that takes it over gives it a step after the last one."""
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        for gate in get(server, "/v1/gates?status=pending")["gates"]:
            run = get(server, f"/v1/runs/{gate['run_id']}")
            if (run["name"], run.get("run_key")) == (name, key) and gate["seq"] > after:
                waiting: dict[str, Any] = gate
                return waiting
        time.sleep(0.05)
    raise AssertionError("no gate opened")


def decide(server: str, gate: dict[str, Any], verdict: str, **more: Any) -> None:  # noqa: F811
    decision = {"decision_id": f"{verdict} {gate['id']}", "verdict": verdict, **more}
    post(server, f"/v1/gates/{gate['id']}/decision", decision)


def gates_of(server: str, run_id: str) -> list[str]:  # noqa: F811
    return [gate["id"] for gate in get(server, f"/v1/gates?run_id={run_id}")["gates"]]


def test_an_approval_survives_a_restart_of_the_script(server: str, agent: Agent) -> None:  # noqa: F811
    gate = agent.killed_at_the_gate(server)
    decide(server, gate, "approve")  # nobody runs the program now

    code, errors = agent.run()
    assert code == 0, errors
    assert agent.done() == ["book 1", "pay 50", "mail"]
    assert gates_of(server, gate["run_id"]) == [gate["id"]], "it asks once"
    assert run_of(server, "travel", agent.key)["status"] == "completed"


def test_a_rejection_survives_a_restart_of_the_script(server: str, agent: Agent) -> None:  # noqa: F811
    gate = agent.killed_at_the_gate(server)
    decide(server, gate, "reject", comment="too much")
    for _ in range(2):
        code, errors = agent.run()
        assert code == 1
        assert "GateRejectedError" in errors
    assert agent.done() == ["book 1"]
    assert gates_of(server, gate["run_id"]) == [gate["id"]]


def test_a_script_that_starts_again_waits_on_the_same_gate(server: str, agent: Agent) -> None:  # noqa: F811
    first = agent.killed_at_the_gate(server)
    second = agent.killed_at_the_gate(server, after=first["seq"])
    waiting = agent.start()
    third = pending_gate(server, "travel", agent.key, after=second["seq"])
    assert first["id"] == second["id"] == third["id"]
    decide(server, third, "approve")
    _, errors = waiting.communicate(timeout=30)
    assert waiting.returncode == 0, errors
    assert agent.done() == ["book 1", "pay 50", "mail"]
    assert gates_of(server, first["run_id"]) == [first["id"]]


def test_the_steps_after_an_approval_get_their_results_in_a_later_pass(
    server: str,  # noqa: F811
    agent: Agent,
) -> None:
    """The step of the approved call moved to a later pass. A third pass still finds it."""
    gate = agent.killed_at_the_gate(server)
    decide(server, gate, "approve")
    waiting = agent.start(50, "twice")
    try:
        second = pending_gate(server, "travel", agent.key)
    finally:
        waiting.kill()
        waiting.communicate()
    assert second["id"] != gate["id"], "one approval is for one call"
    assert agent.done() == ["book 1", "pay 50", "mail"]

    decide(server, second, "approve")
    code, errors = agent.run(50, "twice")
    assert code == 0, errors
    assert agent.done() == ["book 1", "pay 50", "mail", "pay 50"]


def test_an_approval_is_not_for_other_arguments(server: str, agent: Agent) -> None:  # noqa: F811
    gate = agent.killed_at_the_gate(server)
    decide(server, gate, "approve")
    waiting = agent.start(5000)
    try:
        other = pending_gate(server, "travel", agent.key)
    finally:
        waiting.kill()
        waiting.communicate()
    assert other["id"] != gate["id"]
    assert agent.done() == ["book 1"]


def test_a_fork_gets_the_rejection_of_its_source(server: str, key: str) -> None:  # noqa: F811
    done: list[str] = []

    @continua.tool
    def pay(amount: int) -> None:
        done.append(f"pay {amount}")

    def program(key: str) -> str:
        with continua.run("forked", key=key) as run:
            with pytest.raises(continua.GateRejectedError) as rejected:
                pay(50)
            assert rejected.value.comment == "too much"
        return run.run_id

    with ThreadPoolExecutor() as pool:
        first = pool.submit(contextvars.copy_context().run, program, key)
        decide(server, pending_gate(server, "forked", key), "reject", comment="too much")
        run_id = first.result(30)
    for _ in range(2):  # a fork, and a fork of the fork
        run_id = post(server, f"/v1/runs/{run_id}/fork", {})["run"]["id"]
        with pytest.MonkeyPatch.context() as patch:
            patch.setenv("CONTINUA_RUN_ID", run_id)
            assert program(key) == run_id
    assert done == []


async def test_a_call_that_waits_does_not_run_after_the_undo_began(
    server: str,  # noqa: F811
    key: str,  # noqa: F811
) -> None:
    done: list[str] = []

    @continua.tool
    async def hold() -> None:
        done.append("hold")

    @continua.tool
    async def unhold() -> None:
        decide(server, await asyncio.to_thread(pending_gate, server, "sibling", key), "approve")
        with pytest.raises(continua.ContinuaError, match="pay#1 did not run"):
            await paying
        done.append("unhold")

    @continua.tool
    async def pay() -> None:
        done.append("pay")

    with pytest.raises(ValueError, match="stop"):
        async with continua.run("sibling", key=key, on_failure="undo") as run:
            await hold()
            paying = asyncio.create_task(pay())
            await asyncio.to_thread(pending_gate, server, "sibling", key)
            raise ValueError("stop")
    assert done == ["hold", "unhold"]
    assert get(server, f"/v1/runs/{run.run_id}")["status"] == "failed"
