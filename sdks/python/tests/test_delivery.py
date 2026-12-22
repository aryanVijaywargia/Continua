"""How the client delivers to a server that is slow, busy, or breaks connections."""

from __future__ import annotations

import datetime
import email.utils
import json
import os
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
        self.peers: set[Any] = set()
        super().__init__(("127.0.0.1", 0), _Handler)

    @property
    def endpoint(self) -> str:
        return f"http://127.0.0.1:{self.server_address[1]}"


class _Handler(BaseHTTPRequestHandler):
    server: FakeServer
    protocol_version = "HTTP/1.1"  # keeps the connection open

    def do_POST(self) -> None:
        self.server.peers.add(self.client_address)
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


def test_a_refused_request_loses_batch_size_items_at_most(server: FakeServer) -> None:
    client = Continua(server.endpoint, batch_size=10, flush_interval=60)
    server.answers = [(200, None), (400, None)]
    client.ingest(spans=[{"trace_id": "t", "span_id": str(n)} for n in range(95)])
    assert client.flush(timeout=10) == FlushResult(sent=85, failed=10)
    assert max(len(body["spans"]) for body in server.bodies) == 10
    client.shutdown()


def test_a_long_queue_does_not_retry_each_request(server: FakeServer, sleeps: list[float]) -> None:
    client = Continua(server.endpoint, batch_size=1000, max_retries=2)
    client._max_request_items = 1
    server.answers = [(503, None)] * 3 + [(503, None), (200, None), (503, None)]
    client.ingest(spans=[{"trace_id": "t", "span_id": str(n)} for n in range(5)])
    # The first request has two retries, the second none. The third succeeds, so the fourth
    # has its retries again.
    assert client.flush() == FlushResult(sent=3, failed=2)
    assert sleeps == [1.0, 2.0, 1.0]
    client.shutdown()


def test_a_server_that_is_down_does_not_block_for_each_request(
    server: FakeServer, sleeps: list[float], caplog: pytest.LogCaptureFixture
) -> None:
    client = Continua(server.endpoint, batch_size=1000, max_retries=2)
    client._max_request_items = 1
    server.answers = [(503, None)] * 5
    client.ingest(spans=[{"trace_id": "t", "span_id": str(n)} for n in range(50)])
    assert client.flush() == FlushResult(failed=50)
    assert len(server.bodies) == 5, "three attempts, then one each"
    assert "dropped the other 47 queued items" in caplog.text
    client.shutdown()


@pytest.mark.skipif(not hasattr(os, "fork"), reason="needs fork")
@pytest.mark.filterwarnings("ignore:.*fork.*:DeprecationWarning")
def test_a_forked_child_opens_its_own_connection(server: FakeServer) -> None:
    client = Continua(server.endpoint)
    client.add_trace({"trace_id": "parent"})
    assert client.flush().ok  # leaves a connection open
    if (child := os.fork()) == 0:
        client.add_trace({"trace_id": "child"})
        os._exit(0 if client.flush(timeout=10).ok else 1)
    assert os.waitstatus_to_exitcode(os.waitpid(child, 0)[1]) == 0
    client.add_trace({"trace_id": "parent"})
    assert client.flush(timeout=10).ok
    assert len(server.peers) == 2, "the parent and the child have a connection each"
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
