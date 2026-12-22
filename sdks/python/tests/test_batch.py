"""Tests for batch queue."""

from __future__ import annotations

import logging
import os
import threading
import time
from collections.abc import Iterator
from unittest.mock import MagicMock

import pytest

from continua.batch import BatchQueue, DeliveryStats, FlushResult


class SlowServer:
    """A flush callback that waits until open() and records the items of each call."""

    def __init__(self) -> None:
        self.gate = threading.Event()
        self.called = threading.Event()
        self.calls: list[list[dict[str, object]]] = []

    def __call__(self, traces: list, spans: list, events: list) -> int:
        self.called.set()
        assert self.gate.wait(10)
        self.calls.append(traces + spans + events)
        return len(traces) + len(spans) + len(events)


@pytest.fixture
def server() -> Iterator[SlowServer]:
    server = SlowServer()
    yield server
    server.gate.set()


def test_batch_queue_accumulates():
    """Test that batch queue accumulates items."""
    callback = MagicMock(return_value=0)
    queue = BatchQueue(flush_callback=callback, batch_size=10)

    queue.add_trace({"trace_id": "1"})
    queue.add_span({"span_id": "1"})
    queue.add_event({"event_id": "1"})

    # Not flushed yet (below batch size)
    callback.assert_not_called()


def test_batch_queue_flushes_on_size():
    """Test that the background thread flushes when size is reached."""
    callback = MagicMock(return_value=0)
    queue = BatchQueue(flush_callback=callback, batch_size=3)
    queue.start()

    queue.add_trace({"trace_id": "1"})
    queue.add_span({"span_id": "1"})

    # Not yet at size
    callback.assert_not_called()

    # This should trigger flush
    queue.add_event({"event_id": "1"})
    queue.flush(timeout=5)
    callback.assert_called_once()


def test_batch_queue_manual_flush():
    """Test manual flush."""
    callback = MagicMock(return_value=0)
    queue = BatchQueue(flush_callback=callback, batch_size=100)

    queue.add_trace({"trace_id": "1"})
    queue.add_span({"span_id": "1"})

    queue.flush()

    callback.assert_called_once_with(
        [{"trace_id": "1"}],
        [{"span_id": "1"}],
        [],
    )


def test_batch_queue_empty_flush():
    """Test that empty flush doesn't call callback."""
    callback = MagicMock(return_value=0)
    queue = BatchQueue(flush_callback=callback, batch_size=100)

    queue.flush()
    callback.assert_not_called()


def test_batch_queue_shutdown():
    """Test shutdown flushes remaining items."""
    callback = MagicMock(return_value=0)
    queue = BatchQueue(flush_callback=callback, batch_size=100)

    queue.add_trace({"trace_id": "1"})

    queue.shutdown()

    callback.assert_called_once()


def test_adding_does_not_wait_for_the_server(server):
    queue = BatchQueue(flush_callback=server, batch_size=1, flush_interval=60)
    queue.start()

    queue.add_span({"n": 0})
    assert server.called.wait(5)
    began = time.monotonic()
    for n in range(1, 100):
        queue.add_span({"n": n})
    assert time.monotonic() - began < 1

    server.gate.set()
    assert queue.flush(timeout=5).ok
    # One request at a time, and the order stays.
    assert [item["n"] for call in server.calls for item in call] == list(range(100))
    assert len(server.calls) == 2


def test_a_full_queue_drops_and_counts_new_items(server, caplog):
    queue = BatchQueue(flush_callback=server, batch_size=1, flush_interval=60, max_queue_size=10)
    queue.start()
    queue.add_trace({"n": "sending"})
    assert server.called.wait(5)

    with caplog.at_level(logging.WARNING, logger="continua"):
        for n in range(25):
            queue.add_event({"n": n})

    assert queue.stats() == DeliveryStats(queued=11, dropped=15)
    assert len(caplog.records) == 1
    server.gate.set()
    result = queue.flush(timeout=5)
    assert result == FlushResult(sent=11, dropped=15)
    assert not result.ok
    assert queue.flush(timeout=5) == FlushResult(), "each drop is reported once"
    assert queue.stats() == DeliveryStats(sent=11, dropped=15)


def test_adding_with_wait_loses_nothing():
    sent: list[dict[str, object]] = []

    def send(traces: list, spans: list, events: list) -> int:
        sent.extend(spans)
        return len(spans)

    for start in (True, False):
        sent.clear()
        queue = BatchQueue(flush_callback=send, batch_size=5, flush_interval=60, max_queue_size=10)
        if start:
            queue.start()
        for n in range(1000):
            queue.add_span({"n": n}, wait=True)
        assert queue.flush(timeout=5).ok
        assert [span["n"] for span in sent] == list(range(1000))


def test_adding_with_wait_from_the_thread_itself_drops():
    """A log handler that adds items gets the records of the thread that sends."""

    def send(traces: list, spans: list, events: list) -> int:
        for _ in range(5 if spans else 0):
            queue.add_event({}, wait=True)
        return len(spans) + len(events)

    queue = BatchQueue(flush_callback=send, batch_size=1, flush_interval=60, max_queue_size=2)
    queue.start()
    queue.add_span({})
    assert queue.flush(timeout=5).pending == 0
    queue.flush(timeout=5)
    assert queue.stats() == DeliveryStats(sent=3, dropped=3)


def test_threads_that_wait_for_space_do_not_wake_each_other(server):
    queue = BatchQueue(flush_callback=server, batch_size=1, flush_interval=60, max_queue_size=1)
    queue.start()
    queue.add_span({})
    assert server.called.wait(5)
    waiting = [
        threading.Thread(target=queue.add_span, args=({},), kwargs={"wait": True}, daemon=True)
        for _ in range(4)
    ]
    for thread in waiting:
        thread.start()
    before = time.process_time()
    time.sleep(0.5)
    assert time.process_time() - before < 0.25
    server.gate.set()
    for thread in waiting:
        thread.join(5)
    assert queue.flush(timeout=5) == FlushResult(sent=5)


def test_a_log_handler_can_add_items_while_another_thread_drops_one(server):
    """Thread A holds the handler's lock and adds; thread B drops an item, which logs."""
    queue = BatchQueue(flush_callback=server, batch_size=1, flush_interval=60, max_queue_size=1)
    in_handler, about_to_drop = threading.Event(), threading.Event()

    class ToContinua(logging.Handler):
        def emit(self, record: logging.LogRecord) -> None:
            if record.name == "app":
                in_handler.set()
                about_to_drop.wait(5)
                time.sleep(0.1)
            queue.add_event({"log": record.getMessage()})

    def drop() -> None:
        in_handler.wait(5)
        about_to_drop.set()
        queue.add_span({})

    queue.add_trace({})
    handler = ToContinua()
    loggers = [logging.getLogger("app"), logging.getLogger("continua")]
    for logger in loggers:
        logger.addHandler(handler)
    try:
        threads = [
            threading.Thread(target=loggers[0].error, args=("from the app",), daemon=True),
            threading.Thread(target=drop, daemon=True),
        ]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join(5)
        assert not any(thread.is_alive() for thread in threads)
    finally:
        for logger in loggers:
            logger.removeHandler(handler)


def test_flush_and_shutdown_keep_their_timeout(server):
    queue = BatchQueue(flush_callback=server, batch_size=100, flush_interval=60)
    queue.start()
    queue.add_trace({})
    queue.add_span({})

    began = time.monotonic()
    assert queue.flush(timeout=0.1) == FlushResult(pending=2)
    assert queue.shutdown(timeout=0.1) == FlushResult(pending=2)
    assert time.monotonic() - began < 2

    server.gate.set()
    assert queue.shutdown(timeout=5).pending == 0
    queue.add_trace({})
    assert queue.stats() == DeliveryStats(sent=2, dropped=1)
    assert queue.flush(timeout=float("inf")) == FlushResult(dropped=1)


def test_flush_waits_for_a_request_that_the_thread_sends(server):
    queue = BatchQueue(flush_callback=server, batch_size=1, flush_interval=60)
    queue.start()
    queue.add_trace({})
    assert server.called.wait(5)
    threading.Timer(0.2, server.gate.set).start()

    assert queue.flush(timeout=5) == FlushResult(sent=1)
    assert len(server.calls) == 1


@pytest.mark.parametrize("started", [True, False])
def test_failed_items_are_counted(started):
    callback = MagicMock(side_effect=[1, RuntimeError("boom")])
    queue = BatchQueue(flush_callback=callback, batch_size=100)
    if started:
        queue.start()

    queue.add_trace({})
    queue.add_trace({})
    assert queue.flush() == FlushResult(sent=1, failed=1)
    queue.add_trace({})
    result = queue.flush()
    assert result == FlushResult(failed=1)
    assert not result.ok
    assert queue.stats() == DeliveryStats(sent=1, failed=2)


@pytest.mark.skipif(not hasattr(os, "fork"), reason="needs fork")
@pytest.mark.filterwarnings("ignore:.*fork.*:DeprecationWarning")
def test_a_forked_child_sends_its_own_items_only(server):
    """The thread of the parent sends, and holds an item, when the process forks."""
    queue = BatchQueue(flush_callback=server, batch_size=1, flush_interval=60)
    queue.start()
    queue.add_trace({"of": "parent"})
    assert server.called.wait(5)
    queue.add_trace({"of": "parent"})

    child = os.fork()
    if child == 0:
        server.gate.set()
        queue.add_trace({"of": "child"})
        alone = queue.flush(timeout=5) == FlushResult(sent=1) and queue.stats() == DeliveryStats(
            sent=1
        )
        os._exit(0 if alone and server.calls == [[{"of": "child"}]] else 1)
    assert os.waitstatus_to_exitcode(os.waitpid(child, 0)[1]) == 0
    server.gate.set()
    assert queue.flush(timeout=5) == FlushResult(sent=2)
