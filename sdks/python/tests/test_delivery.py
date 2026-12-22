"""How the client delivers to a server that is slow, busy, or breaks connections."""

from __future__ import annotations

import datetime
import email.utils
import json
import threading
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

import pytest

from continua import Continua, FlushResult
from continua.client import _retry_after_seconds


class FakeServer(ThreadingHTTPServer):
    """Gives each request the next answer: a status with a Retry-After, or "break"."""

    daemon_threads = True

    def __init__(self) -> None:
        self.answers: list[tuple[int, str | None] | str] = []
        self.bodies: list[dict[str, Any]] = []
        super().__init__(("127.0.0.1", 0), _Handler)

    @property
    def endpoint(self) -> str:
        return f"http://127.0.0.1:{self.server_address[1]}"


class _Handler(BaseHTTPRequestHandler):
    server: FakeServer

    def do_POST(self) -> None:
        body = self.rfile.read(int(self.headers["Content-Length"]))
        self.server.bodies.append(json.loads(body))
        answer = self.server.answers.pop(0) if self.server.answers else (200, None)
        if isinstance(answer, str):
            self.close_connection = True
            return
        status, retry_after = answer
        self.send_response(status)
        if retry_after is not None:
            self.send_header("Retry-After", retry_after)
        self.send_header("Content-Length", "2")
        self.end_headers()
        self.wfile.write(b"{}")

    def log_message(self, *args: Any) -> None:
        pass


@pytest.fixture
def server() -> Iterator[FakeServer]:
    with FakeServer() as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        yield server
        server.shutdown()


@pytest.fixture
def sleeps(monkeypatch: pytest.MonkeyPatch) -> list[float]:
    sleeps: list[float] = []
    monkeypatch.setattr("continua.client.time.sleep", sleeps.append)
    monkeypatch.setattr("continua.client.random.random", lambda: 0.0)
    return sleeps


@pytest.mark.parametrize(
    ("answer", "delay"),
    [
        ((429, "7"), 7.0),
        ((429, "3600"), 30.0),
        ((429, "0"), 1.0),
        ((429, None), 1.0),
        ((429, "soon"), 1.0),
        ((503, "7"), 7.0),
        ((408, None), 1.0),
        ("break", 1.0),
    ],
)
def test_a_retry_stores_the_batch_once(
    server: FakeServer, sleeps: list[float], answer: Any, delay: float
) -> None:
    server.answers = [answer]
    client = Continua(server.endpoint)

    client.add_trace({"trace_id": "t"})
    assert client.flush() == FlushResult(sent=1)

    assert sleeps == [delay]
    first, second = server.bodies
    assert first == second, "the retry keeps the batch_key"
    assert client.shutdown() == FlushResult()


def test_refused_and_exhausted_batches_count_as_failed(
    server: FakeServer, sleeps: list[float], caplog: pytest.LogCaptureFixture
) -> None:
    client = Continua(server.endpoint, max_retries=2)
    server.answers = [(400, None)]
    client.add_trace({"trace_id": "t"})
    assert client.flush() == FlushResult(failed=1)

    server.answers = [(429, "2")] * 3
    client.ingest(traces=[{"trace_id": "t"}], spans=[{"trace_id": "t", "span_id": "s"}])
    assert client.flush() == FlushResult(failed=2)
    assert sleeps == [2.0, 2.0]

    client.add_trace({"trace_id": "t"})
    assert client.flush().ok
    stats = client.stats()
    assert (stats.queued, stats.sent, stats.failed, stats.dropped) == (0, 1, 3, 0)
    assert "dropped 1 traces, 1 spans" in caplog.text
    client.shutdown()


def test_shutdown_is_safe_to_repeat(server: FakeServer) -> None:
    client = Continua(server.endpoint)
    client.add_trace({"trace_id": "t"})
    assert client.shutdown(timeout=5) == FlushResult(sent=1)
    assert client.shutdown(timeout=5) == FlushResult()
    client.add_trace({"trace_id": "late"})
    assert client.stats().dropped == 1


def test_retry_after_can_be_a_date() -> None:
    now = datetime.datetime.now(datetime.timezone.utc)
    in_a_minute = email.utils.format_datetime(now + datetime.timedelta(minutes=1), usegmt=True)
    assert _retry_after_seconds(in_a_minute) == pytest.approx(60, abs=5)
    assert _retry_after_seconds("Wed, 21 Oct 2015 07:28:00 GMT") == 0
    assert _retry_after_seconds("-5") == 0
    assert _retry_after_seconds("9" * 400) is None
