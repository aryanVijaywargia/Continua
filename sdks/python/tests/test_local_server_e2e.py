"""End-to-end test of the local-first server: no Postgres, data in $CONTINUA_HOME.

It starts the `continua` binary at CONTINUA_BIN with no DATABASE_URL and a CONTINUA_HOME
that does not exist yet, sends a trace with Continua.init(), and reads it back after a
restart (#453). It is skipped when CONTINUA_BIN is not set.

To run it: make e2e-sqlite
"""

from __future__ import annotations

import os
import signal
import socket
import subprocess
import time
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

import httpx
import pytest

from continua import Continua, span, trace

CONTINUA_BIN = os.environ.get("CONTINUA_BIN", "")

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


@contextmanager
def running_server(home: Path, port: int) -> Iterator[str]:
    """Run `continua` with no subcommand, as a user does, until the block ends."""
    env = {
        key: value
        for key, value in os.environ.items()
        if key not in {"DATABASE_URL", "HOST", "CONTINUA_AUTH_TOKEN", "LOG_LEVEL"}
    }
    env.update({"CONTINUA_HOME": str(home), "PORT": str(port)})
    endpoint = f"http://127.0.0.1:{port}"
    server = subprocess.Popen(
        [CONTINUA_BIN],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    try:
        deadline = time.monotonic() + 30
        while True:
            if server.poll() is not None:
                pytest.fail(f"continua exited with {server.returncode}:\n{server.stdout.read()}")
            try:
                if httpx.get(f"{endpoint}/api/health", timeout=1.0).status_code == 200:
                    break
            except httpx.RequestError:
                pass
            if time.monotonic() > deadline:
                pytest.fail("continua did not answer /api/health in 30 s")
            time.sleep(0.1)
        yield endpoint
    finally:
        server.send_signal(signal.SIGINT)
        output, _ = server.communicate(timeout=30)
    assert server.returncode == 0, output
    assert f"Data: {home / 'continua.db'}" in output


def stored_trace(endpoint: str, name: str) -> dict[str, Any]:
    response = httpx.get(f"{endpoint}/api/traces", timeout=5.0)
    response.raise_for_status()
    matches = [item for item in response.json()["traces"] if item["name"] == name]
    assert len(matches) == 1, response.json()
    return matches[0]


def test_sdk_trace_is_stored_in_continua_home_without_postgres(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    home = tmp_path / "home"
    port = free_port()
    name = "local-first-e2e"

    with running_server(home, port) as endpoint:
        assert (home / "continua.db").is_file()

        monkeypatch.setenv("CONTINUA_ENDPOINT", endpoint)
        for key in ("CONTINUA_PROJECT", "CONTINUA_AUTH_TOKEN"):
            monkeypatch.delenv(key, raising=False)
        client = Continua.init()

        @trace(name=name)
        def agent() -> None:
            with span("answer", kind="llm") as answer:
                answer.set_input({"question": "where is my data?"})
                answer.set_output({"answer": "in continua.db"})

        agent()
        client.flush()
        client.shutdown()
        Continua._instance = None

        record = stored_trace(endpoint, name)
        spans = httpx.get(f"{endpoint}/api/traces/{record['id']}/spans", timeout=5.0)
        spans.raise_for_status()
        assert [item["name"] for item in spans.json()["spans"]] == ["answer"]

        engine = httpx.get(f"{endpoint}/v1/engine/health", timeout=5.0)
        assert engine.status_code == 501
        assert engine.json()["code"] == "engine_unavailable"

    with running_server(home, port) as endpoint:
        assert stored_trace(endpoint, name)["id"] == record["id"]
