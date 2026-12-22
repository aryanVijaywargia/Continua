"""Batch queue for accumulating and sending traces, spans, and events."""

from __future__ import annotations

import logging
import os
import threading
import time
import weakref
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger("continua")

DEFAULT_MAX_QUEUE_SIZE = 10_000


@dataclass(frozen=True)
class FlushResult:
    """What happened to the items since the last flush().

    The background thread can have sent some of them before the call. When two threads flush
    at the same time, each item counts in one of the results.

    Attributes:
        sent: Items that the server stored.
        failed: Items that the server refused, that failed after all retries, or that
            could not be encoded. The log has the reason.
        pending: Items that were still not sent when the timeout ended. After a flush()
            the SDK goes on sending them.
        dropped: Items that found the queue full or the client shut down.
    """

    sent: int = 0
    failed: int = 0
    pending: int = 0
    dropped: int = 0

    @property
    def ok(self) -> bool:
        """True when nothing failed, is pending, or was dropped."""
        return self.failed == 0 and self.pending == 0 and self.dropped == 0


@dataclass(frozen=True)
class DeliveryStats:
    """Counts of the items of a client since it started.

    Attributes:
        queued: Items that wait in the queue or are being sent now.
        sent: Items that the server stored.
        failed: Items lost because the server refused them, because a request failed after
            all retries, or because they could not be encoded.
        dropped: Items lost because the queue was full or the client was shut down.
    """

    queued: int = 0
    sent: int = 0
    failed: int = 0
    dropped: int = 0


class BatchQueue:
    """Thread-safe queue for batching observability data.

    One background thread sends what is queued, when the batch size is reached or the flush
    interval ends. Adding an item never waits for the network. The queue has a limit: an
    item that comes when it is full is dropped and counted.
    """

    def __init__(
        self,
        flush_callback: Callable[
            [list[dict[str, Any]], list[dict[str, Any]], list[dict[str, Any]]], int
        ],
        batch_size: int = 100,
        flush_interval: float = 5.0,
        max_queue_size: int = DEFAULT_MAX_QUEUE_SIZE,
    ) -> None:
        """Create a new BatchQueue.

        Args:
            flush_callback: Function that sends (traces, spans, events) and returns how
                many of them the server stored
            batch_size: Queued items that start a flush before the interval ends
            flush_interval: Seconds between flushes
            max_queue_size: Most items that wait in the queue, without those that are being
                sent. More are dropped
        """
        self._flush_callback = flush_callback
        self._batch_size = batch_size
        self._flush_interval = flush_interval
        self._max_queue_size = max(max_queue_size, 1)
        self._shutdown = False
        self._reset()

        # A forked child has no copy of the background thread, and a lock that a thread of
        # the parent held stays locked there. Its queue and counts start empty: the parent
        # sends what it had queued.
        if hasattr(os, "register_at_fork"):
            this = weakref.ref(self)
            os.register_at_fork(after_in_child=lambda: _reset_in_child(this))

    def _reset(self) -> None:
        # Notified when the thread has work and when it finished some.
        self._changed = threading.Condition()
        self._traces: list[dict[str, Any]] = []
        self._spans: list[dict[str, Any]] = []
        self._events: list[dict[str, Any]] = []
        # Counts of items since the start. An item is finished when it was sent or failed.
        self._added = self._finished = self._sent = self._failed = 0
        self._dropped = 0
        self._reported = (0, 0, 0)  # sent, failed, dropped at the last flush()
        self._flush_asked = False
        self._dropping = False
        self._started = False
        self._thread: threading.Thread | None = None

    def start(self) -> None:
        """Start the background flush thread."""
        with self._changed:
            self._started = True
            self._ensure_thread()

    def add_trace(self, trace: dict[str, Any], *, wait: bool = False) -> None:
        """Add a trace to the queue. When the queue is full, wait for space or drop it."""
        self._add("_traces", trace, wait)

    def add_span(self, span: dict[str, Any], *, wait: bool = False) -> None:
        """Add a span to the queue, as add_trace does."""
        self._add("_spans", span, wait)

    def add_event(self, event: dict[str, Any], *, wait: bool = False) -> None:
        """Add an event to the queue, as add_trace does."""
        self._add("_events", event, wait)

    def flush(self, timeout: float | None = None) -> FlushResult:
        """Send what is queued now and wait until that is done.

        The result counts every item since the last flush(), also those that the background
        thread sent before this call.

        Pass a timeout when you call it from a log handler: the thread that sends can wait
        for the lock of that handler.

        Args:
            timeout: Most seconds to wait. None waits until all retries are done
        """
        deadline = None if timeout is None else time.monotonic() + timeout
        with self._changed:
            goal = self._added
            if self._finished < goal:
                self._ask_flush()
            while self._finished < goal:
                if self._thread is threading.current_thread():
                    break  # a log handler that flushes would wait for itself
                left = 1.0 if deadline is None else deadline - time.monotonic()
                if left <= 0:
                    break
                self._wait_for_thread(left)
            sent, failed, dropped = self._reported
            self._reported = (self._sent, self._failed, self._dropped)
            return FlushResult(
                sent=self._sent - sent,
                failed=self._failed - failed,
                pending=max(goal - self._finished, 0),
                dropped=self._dropped - dropped,
            )

    def shutdown(self, timeout: float | None = None) -> FlushResult:
        """Send the remaining items and stop. Items added from now on are dropped.

        Args:
            timeout: Most seconds to wait. None waits until all retries are done
        """
        with self._changed:
            self._shutdown = True
            self._dropping = False
        result = self.flush(timeout)
        with self._changed:
            self._changed.notify_all()
        if result.pending:
            logger.error(
                "Continua: shut down with %d items not sent after %s s", result.pending, timeout
            )
        return result

    def stats(self) -> DeliveryStats:
        """Return the counts of the items since the start."""
        with self._changed:
            return DeliveryStats(
                queued=self._added - self._finished,
                sent=self._sent,
                failed=self._failed,
                dropped=self._dropped,
            )

    # The methods below that say "locked" run with self._changed held.

    def _add(self, queue: str, item: dict[str, Any], wait: bool) -> None:
        """Queue one item, or drop it. Not locked."""
        with self._changed:
            # The thread itself does not wait: it would wait for its own work.
            wait = wait and self._thread is not threading.current_thread()
            while wait and not self._shutdown and self._size() >= self._max_queue_size:
                if not self._flush_asked:  # else the waiting threads wake each other
                    self._ask_flush()
                self._wait_for_thread(1.0)
            size = self._size()
            if not self._shutdown and size < self._max_queue_size:
                getattr(self, queue).append(item)
                self._added += 1
                if size + 1 >= self._batch_size:
                    self._ask_flush()
                else:
                    self._ensure_thread()
                return
            self._dropped += 1
            if self._dropping:
                return  # one record for each time that the queue fills, not for each item
            self._dropping = True
            reason = (
                "the client is shut down"
                if self._shutdown
                else f"the queue is full ({size} items). Is the server slow or down?"
            )
        # Without the lock: a log handler can have its own lock and add items too.
        logger.warning("Continua: new items are dropped, because %s", reason)

    def _wait_for_thread(self, seconds: float) -> None:
        """Wait until the thread finished something, a second at most. Locked.

        Without a thread, which Python does not start while the interpreter exits, it sends
        what is queued.
        """
        if self._size() and (self._thread is None or not self._thread.is_alive()):
            self._changed.release()
            try:
                self._send_queued()
            finally:
                self._changed.acquire()
        else:
            # In short waits: a signal handler that flushes can take the notification.
            self._changed.wait(min(seconds, 1.0))

    def _size(self) -> int:
        return len(self._traces) + len(self._spans) + len(self._events)

    def _ask_flush(self) -> None:
        """Wake the thread. Locked."""
        self._flush_asked = True
        self._ensure_thread()
        self._changed.notify_all()

    def _ensure_thread(self) -> None:
        """Start the thread when start() was called and it does not run. Locked."""
        if self._thread is not None and self._thread.is_alive():
            return
        self._thread = None
        if not self._started:
            return
        thread = threading.Thread(target=self._flush_loop, daemon=True, name="continua-batch-flush")
        try:
            thread.start()
        except RuntimeError:  # the interpreter exits
            return
        self._thread = thread

    def _flush_loop(self) -> None:
        """Send what is queued at each interval or when asked, until the shutdown."""
        while True:
            with self._changed:
                if not self._flush_asked and not self._shutdown:
                    self._changed.wait(self._flush_interval)
                if self._shutdown and not self._size():
                    return
            self._send_queued()

    def _send_queued(self) -> None:
        """Send what is queued, without the lock, so that adding an item does not wait."""
        with self._changed:
            self._flush_asked = False
            traces, spans, events = self._traces, self._spans, self._events
            count = self._size()
            if not count:
                return
            self._traces, self._spans, self._events = [], [], []
            self._dropping = False
        sent = 0
        try:
            sent = self._flush_callback(traces, spans, events)
        except Exception as e:
            logger.error("Continua: flush failed, dropped the batch: %s", e)
        finally:
            with self._changed:
                self._sent += sent
                self._failed += count - sent
                self._finished += count
                self._changed.notify_all()


def _reset_in_child(ref: weakref.ref[BatchQueue]) -> None:
    queue = ref()
    if queue is not None:
        started = queue._started
        queue._reset()
        queue._started = started
