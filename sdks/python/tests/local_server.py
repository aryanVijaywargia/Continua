"""Starts the `continua` binary at CONTINUA_BIN for the end-to-end tests: no DATABASE_URL, and
the data in a CONTINUA_HOME of the test.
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

import httpx
import pytest

CONTINUA_BIN = os.environ.get("CONTINUA_BIN", "")


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


@contextmanager
def running_server(home: Path, port: int) -> Iterator[str]:
    """Run `continua` with no subcommand, as a user does, until the block ends."""
    server = start_server(home, port)
    try:
        yield f"http://127.0.0.1:{port}"
    finally:
        server.send_signal(signal.SIGINT)
        server.wait(timeout=30)
    output = log_of(home).read_text()
    assert server.returncode == 0, output
    assert f"Data: {home / 'continua.db'}" in output


def log_of(home: Path) -> Path:
    return home.with_name(home.name + ".log")


def start_server(home: Path, port: int) -> subprocess.Popen[bytes]:
    """Start `continua`, and return when it answers."""
    env = {
        key: value
        for key, value in os.environ.items()
        if key not in {"DATABASE_URL", "HOST", "CONTINUA_AUTH_TOKEN", "LOG_LEVEL"}
    }
    env.update({"CONTINUA_HOME": str(home), "PORT": str(port)})
    endpoint = f"http://127.0.0.1:{port}"
    # A file, not a pipe: a pipe that nobody reads gets full, and then the server blocks.
    with log_of(home).open("ab") as log:
        server = subprocess.Popen([CONTINUA_BIN], env=env, stdout=log, stderr=log)
    deadline = time.monotonic() + 30
    while True:
        if server.poll() is not None:
            pytest.fail(f"continua exited with {server.returncode}:\n{log_of(home).read_text()}")
        try:
            if httpx.get(f"{endpoint}/api/health", timeout=1.0).status_code == 200:
                return server
        except httpx.RequestError:
            pass
        if time.monotonic() > deadline:
            server.kill()
            pytest.fail("continua did not answer /api/health in 30 s")
        time.sleep(0.1)
