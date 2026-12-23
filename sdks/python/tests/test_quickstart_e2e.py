"""End-to-end tests of the quickstart for durable runs and of the example agent, as a reader runs
them, with the `continua` binary at CONTINUA_BIN (#610).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import importlib.util
import os
import re
import signal
import subprocess
import sys
import threading
from pathlib import Path
from typing import Any

import pytest

from tests.local_server import CONTINUA_BIN
from tests.model_server import Model, anthropic_message
from tests.test_run_e2e import environment, key, run_of, server

__all__ = ["environment", "key", "server"]  # fixtures

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")

SDK = Path(__file__).parent.parent
PAGE = SDK.parent.parent / "docs-site" / "guides" / "resume-an-agent.mdx"


def blocks(language: str) -> list[str]:
    return re.findall(rf"```{language}\n(.*?)```", PAGE.read_text(), re.DOTALL)


def test_the_quickstart(server: str, tmp_path: Path) -> None:
    """The agent of the page prints what the page says, in the first pass and in the second."""
    (code,) = blocks("python agent.py")
    script = tmp_path / "agent.py"
    script.write_text(code)
    first, second = blocks("text")
    command = [sys.executable, str(script)]
    unbuffered = {**os.environ, "PYTHONUNBUFFERED": "1"}

    printed = ""
    with subprocess.Popen(
        command, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, env=unbuffered
    ) as agent:
        assert agent.stdout is not None and agent.stderr is not None
        limit = threading.Timer(60, agent.kill)
        limit.start()
        for line in agent.stdout:
            printed += line
            if line == "receipt for order-2\n":
                agent.send_signal(signal.SIGINT)
        limit.cancel()
        assert agent.stderr.read().rstrip().endswith("KeyboardInterrupt")
    assert printed + "^C\n" == first

    again = subprocess.run(command, capture_output=True, text=True, timeout=60, check=True)
    assert again.stdout == second
    assert again.stderr == ""
    assert run_of(server, "refund-agent", "ticket-17")["status"] == "completed"

    third = subprocess.run(command, capture_output=True, text=True, timeout=60, check=False)
    assert "RunEndedError" in third.stderr


def test_the_example_agent(server: str, key: str, capsys: pytest.CaptureFixture[str]) -> None:
    """Claude, played by a script, handles a ticket. The program dies after the refund."""
    path = SDK / "examples" / "support_agent.py"
    spec = importlib.util.spec_from_file_location("support_agent", path)
    assert spec is not None and spec.loader is not None
    agent = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(agent)
    calls: list[tuple[str, dict[str, Any]]] = [
        ("read_ticket", {"ticket": key}),
        ("refund", {"order": "4411", "amount": 20}),
        ("send_mail", {"ticket": key, "text": "You get your money back."}),
    ]
    model = Model()
    power = True

    def answer(number: int, library: Any) -> Any:
        turn = sum(message["role"] == "assistant" for message in model.requests[-1]["messages"])
        if turn == 2 and not power:
            raise KeyboardInterrupt
        if turn == len(calls):
            return None
        name, arguments = calls[turn]
        use = {"type": "tool_use", "id": f"id-{number}", "name": name, "input": arguments}
        return library.Response(200, json=anthropic_message([use], "tool_use"))

    model.instead = answer
    power = False
    with pytest.raises(KeyboardInterrupt):
        agent.main(key, model.client("Anthropic"))
    assert "paying 20 for the order 4411" in capsys.readouterr().out
    power = True
    assert agent.main(key, model.client("Anthropic")) == "answer 5"
    printed = capsys.readouterr().out
    assert "Claude calls refund" in printed
    assert "paying" not in printed
    assert "sending a mail" in printed
    assert run_of(server, "support-agent", key)["status"] == "completed"
