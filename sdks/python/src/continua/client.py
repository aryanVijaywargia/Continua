"""Continua client for sending traces to the server."""

from __future__ import annotations

import atexit
import dataclasses
import datetime
import decimal
import email.utils
import enum
import json
import logging
import math
import operator
import os
import random
import re
import time
import uuid
import weakref
from collections.abc import Iterable, Iterator, Mapping
from functools import cached_property
from pathlib import PurePath
from typing import Any

import httpx
from pydantic import BaseModel

from ._connection import resolve_connection
from .batch import DEFAULT_MAX_QUEUE_SIZE, BatchQueue, DeliveryStats, FlushResult
from .exceptions import (
    AuthenticationError,
    NetworkError,
    RateLimitError,
    ValidationError,
)

logger = logging.getLogger("continua")

# Module-level reference for shutdown handler
_current_client: Continua | None = None
_atexit_registered: bool = False

# Retry configuration
DEFAULT_MAX_RETRIES = 3
DEFAULT_BASE_DELAY = 1.0  # seconds
DEFAULT_MAX_DELAY = 30.0  # seconds
# How long shutdown(), and so the exit of the program, waits for the server.
DEFAULT_SHUTDOWN_TIMEOUT = 30.0  # seconds
# The answers that a retry can change, besides 5xx: a timeout and too many requests.
_RETRY_STATUSES = (408, 429)

# The server answers 413 to an ingest body over 5 MiB (internal/api/server.go MaxBodySize).
# Requests are packed to 4 MiB, so JSON framing and encoder differences stay under it.
_MAX_REQUEST_BYTES = 4 * 1024 * 1024
# Requests that fail in a row before a flush gives up on the rest of the queue.
_MAX_FAILED_REQUESTS = 3
# The server keeps at most 64 KiB of a payload. A cut stays above that, so the server
# still truncates the payload and marks it truncated.
_PAYLOAD_CUT_BYTES = 128 * 1024
# A cut object keeps entries up to this size, which still holds one entry cut to
# _PAYLOAD_CUT_BYTES.
_OBJECT_CUT_BYTES = 2 * _PAYLOAD_CUT_BYTES
# The unbounded fields of a trace, span, or event that a cut may shorten.
_CUT_FIELDS = ("input", "output", "metadata", "payload", "message")
# The server types these as JSON objects, so a cut keeps them objects: a string there
# would fail validation for the whole request.
_OBJECT_FIELDS = ("metadata", "payload")
# The fields that the server types as numbers (IngestSpanInput and IngestEventInput in
# contracts/openapi/openapi.yaml), and whether each is an integer. A value there that is
# not a JSON number fails the whole request.
_NUMBER_FIELDS: dict[str, dict[str, bool]] = {
    "spans": {
        "prompt_tokens": True,
        "completion_tokens": True,
        "total_tokens": True,
        "total_cost": False,
        "sequence": True,
        "depth": True,
    },
    "events": {"sequence": True},
}
# json writes a NUL character as this escape. The server rejects a whole request with a
# NUL in any string.
_NUL_ESCAPE = b"\\u0000"

# The characters that no request can carry: NUL, and a surrogate, which UTF-8 cannot encode.
# A string gets a lone surrogate from JSON that was cut inside an emoji, for example.
_UNSTORABLE = re.compile("[\x00\ud800-\udfff]")


def _module_shutdown() -> None:
    """Module-level shutdown handler called once at exit."""
    global _current_client
    if _current_client is not None:
        _current_client._do_shutdown()
        _current_client = None


def _reconnect_in_child(ref: weakref.ref[Continua]) -> None:
    """Give a forked child its own connections: two processes cannot share one."""
    client = ref()
    if client is not None:
        # Kept, not closed: the parent still uses it. The next request makes a new one.
        client._parent_client = client.__dict__.pop("_client", None)


def _get_client_if_initialized() -> Continua | None:
    """Return the global client when initialized, otherwise None."""
    return Continua._instance


class Continua:
    """Main client for the Continua observability platform.

    Provides a singleton pattern for easy access across the application.

    Example:
        # Initialize once at application startup
        Continua.init()

        # Use decorators and context managers throughout your code
        @trace
        def my_agent():
            with span("llm_call", kind="llm") as s:
                # do work
                s.set_output({"result": "..."})
    """

    _instance: Continua | None = None

    def __init__(
        self,
        endpoint: str | None = None,
        *,
        project: str | None = None,
        token: str | None = None,
        batch_size: int = 100,
        flush_interval: float = 5.0,
        max_retries: int = DEFAULT_MAX_RETRIES,
        base_delay: float = DEFAULT_BASE_DELAY,
        max_delay: float = DEFAULT_MAX_DELAY,
        max_queue_size: int = DEFAULT_MAX_QUEUE_SIZE,
    ) -> None:
        """Create a new Continua client.

        Args:
            endpoint: Server URL. Defaults to CONTINUA_ENDPOINT, else
                http://localhost:8080
            project: Project name, sent as X-Continua-Project. Defaults to
                CONTINUA_PROJECT, else the server's "default" project
            token: Bearer token for a server with CONTINUA_AUTH_TOKEN set.
                Defaults to CONTINUA_AUTH_TOKEN
            batch_size: Queued items that start a flush before the interval ends
            flush_interval: Seconds between auto-flushes
            max_retries: Maximum retry attempts for transient errors
            base_delay: Base delay for exponential backoff (seconds)
            max_delay: Maximum delay between retries (seconds)
            max_queue_size: Most items that wait in the queue. When the server is slow or
                down and the queue is full, new items are dropped and counted in stats()
        """
        global _current_client, _atexit_registered

        self.endpoint, self.headers = resolve_connection(endpoint, project, token)
        self.max_retries = max_retries
        self.base_delay = base_delay
        self.max_delay = max_delay

        self._max_request_items = max(batch_size, 1)
        # Requests of this flush that failed in a row, each after its retries.
        self._failed_requests = 0
        # In a forked child: the connections of the parent.
        self._parent_client: httpx.Client | None = None
        if hasattr(os, "register_at_fork"):
            this = weakref.ref(self)
            os.register_at_fork(after_in_child=lambda: _reconnect_in_child(this))
        self._batch = BatchQueue(
            flush_callback=self._send_batch,
            batch_size=batch_size,
            flush_interval=flush_interval,
            max_queue_size=max_queue_size,
        )
        self._batch.start()

        # Register module-level shutdown handler once
        _current_client = self
        if not _atexit_registered:
            atexit.register(_module_shutdown)
            _atexit_registered = True

    @cached_property
    def _client(self) -> httpx.Client:
        return httpx.Client(base_url=self.endpoint, headers=self.headers, timeout=30.0)

    @classmethod
    def init(cls, endpoint: str | None = None, **kwargs: Any) -> Continua:
        """Initialize the global Continua client.

        Args:
            endpoint: Server URL. Defaults to CONTINUA_ENDPOINT, else
                http://localhost:8080
            **kwargs: Additional arguments passed to __init__, such as project and token

        Returns:
            The global Continua instance
        """
        if cls._instance is not None:
            cls._instance.shutdown()
        cls._instance = cls(endpoint, **kwargs)
        return cls._instance

    @classmethod
    def get_instance(cls) -> Continua:
        """Get the global Continua instance.

        Raises:
            RuntimeError: If Continua.init() hasn't been called
        """
        if cls._instance is None:
            raise RuntimeError("Continua not initialized. Call Continua.init() first.")
        return cls._instance

    def add_trace(self, trace: dict[str, Any]) -> None:
        """Add a trace to the batch queue."""
        self._batch.add_trace(trace)

    def add_span(self, span: dict[str, Any]) -> None:
        """Add a span to the batch queue."""
        self._batch.add_span(span)

    def add_event(self, event: dict[str, Any]) -> None:
        """Add an event to the batch queue."""
        self._batch.add_event(event)

    def flush(self, timeout: float | None = None) -> FlushResult:
        """Send what is queued now and wait until that is done.

        Args:
            timeout: Most seconds to wait. None waits until all retries are done

        Returns:
            How many items were sent, failed, and were dropped since the last flush(), and
            how many are still pending
        """
        return self._batch.flush(timeout)

    def stats(self) -> DeliveryStats:
        """Return how many items are queued, sent, failed, and dropped since the start."""
        return self._batch.stats()

    def ingest(
        self,
        *,
        traces: list[dict[str, Any]] | None = None,
        spans: list[dict[str, Any]] | None = None,
        events: list[dict[str, Any]] | None = None,
        flush: bool = False,
    ) -> FlushResult | None:
        """Add traces, spans, and events to the batch queue for ingestion.

        This method adds items to the batch queue, which will be flushed
        automatically based on batch_size and flush_interval settings.
        Use flush=True for immediate send (useful for dev scripts).

        When the queue is full, it waits until the client sent some items. The other methods
        that add items drop them then. Don't call it from a log handler: the thread that
        sends can wait for the lock of that handler.

        Args:
            traces: List of trace dictionaries to ingest
            spans: List of span dictionaries to ingest
            events: List of event dictionaries to ingest
            flush: If True, flush immediately after adding items

        Returns:
            The result of the flush, with flush=True

        Example:
            # Add to batch queue (will be flushed automatically)
            client.ingest(
                traces=[{"trace_id": "t1", "name": "my_trace"}],
                spans=[{"trace_id": "t1", "span_id": "s1", "name": "my_span"}],
            )

            # Add and flush immediately
            client.ingest(traces=[...], flush=True)
        """
        for trace in traces or []:
            self._batch.add_trace(trace, wait=True)
        for span in spans or []:
            self._batch.add_span(span, wait=True)
        for event in events or []:
            self._batch.add_event(event, wait=True)

        return self.flush() if flush else None

    def shutdown(self, timeout: float | None = DEFAULT_SHUTDOWN_TIMEOUT) -> FlushResult:
        """Send the queued items and close the client. Items added later are dropped.

        The SDK does this when the program exits. A second call does nothing.

        Args:
            timeout: Most seconds to wait. None waits until all retries are done

        Returns:
            How many items were sent, failed, and are lost because the time ended (pending)
        """
        global _current_client
        result = self._do_shutdown(timeout)
        if _current_client is self:
            _current_client = None
        return result

    def _do_shutdown(self, timeout: float | None = DEFAULT_SHUTDOWN_TIMEOUT) -> FlushResult:
        """Internal shutdown logic."""
        result = self._batch.shutdown(timeout)
        if "_client" in self.__dict__:
            self._client.close()
        return result

    def _send_batch(
        self,
        traces: list[dict[str, Any]],
        spans: list[dict[str, Any]],
        events: list[dict[str, Any]],
    ) -> int:
        """Send queued items in requests that each fit under the server body limit.

        When the server is down, the first request has all its retries, the next ones have
        none, and after _MAX_FAILED_REQUESTS the rest is dropped. A long queue would
        otherwise block the client for many minutes.

        Returns how many items the server stored.
        """
        items = (
            [("traces", item) for item in traces]
            + [("spans", item) for item in spans]
            + [("events", item) for item in events]
        )
        sent = 0
        tried = 0
        self._failed_requests = 0
        for chunk in _pack(items, self._max_request_items):
            sent += self._send_chunk(chunk)
            tried += len(chunk)
            if self._failed_requests >= _MAX_FAILED_REQUESTS and tried < len(items):
                logger.error(
                    "Continua: dropped the other %d queued items: %d requests in a row failed",
                    len(items) - tried,
                    self._failed_requests,
                )
                break
        return sent

    def _send_chunk(self, chunk: list[tuple[str, bytes]]) -> int:
        """Send one ingest request, splitting it again if the server answers 413.

        Returns how many items the server stored.
        """
        try:
            self._send_with_retry("/v1/ingest", _request_body(chunk))
            return len(chunk)
        except Exception as e:
            cause = e.__cause__
            too_large = (
                isinstance(cause, httpx.HTTPStatusError) and cause.response.status_code == 413
            )
            if too_large and len(chunk) > 1:
                middle = len(chunk) // 2
                return self._send_chunk(chunk[:middle]) + self._send_chunk(chunk[middle:])
            # Log but don't raise - we don't want to crash the application
            kinds = [kind for kind, _ in chunk]
            dropped = ", ".join(
                f"{kinds.count(kind)} {kind}" for kind in ("traces", "spans", "events")
            )
            logger.error("Continua: dropped %s: %s", dropped, e)
            return 0

    def _send_with_retry(self, path: str, body: bytes) -> httpx.Response:
        """POST a JSON body to path, with exponential backoff retry.

        Every attempt sends the same bytes, so a retry keeps the body's batch_key and the
        server stores the batch once. A retry waits as long as a Retry-After header asks,
        max_delay at most. After a request that failed so, the next ones have no retries.

        Args:
            path: API path to call
            body: Encoded JSON body to send

        Returns:
            The successful response

        Raises:
            AuthenticationError: On 401 (no retry)
            RateLimitError: On 429, after all retries exhausted
            ValidationError: On 400 (no retry)
            NetworkError: After all retries exhausted
        """
        last_exception: Exception | None = None
        retry_after: float | None = None

        max_retries = 0 if self._failed_requests else self.max_retries

        for attempt in range(max_retries + 1):
            try:
                # The same Content-Type header that httpx sets for json=.
                response = self._client.post(
                    path, content=body, headers={"Content-Type": "application/json"}
                )

                # Handle specific HTTP error codes
                if response.status_code == 401:
                    raise AuthenticationError()

                if response.status_code == 400:
                    try:
                        error_body = response.json()
                        details = error_body.get("message", str(error_body))
                    except Exception:
                        details = response.text
                    raise ValidationError("Request validation failed", details=details)

                response.raise_for_status()
                self._failed_requests = 0
                return response

            except (AuthenticationError, ValidationError):
                # Don't retry these errors
                raise

            except httpx.TransportError as e:
                # The connection failed, broke or timed out.
                last_exception, retry_after = e, None

            except httpx.HTTPStatusError as e:
                status = e.response.status_code
                if status < 500 and status not in _RETRY_STATUSES:
                    raise NetworkError(f"HTTP error {status}", retry_count=attempt, cause=e)
                last_exception = e
                retry_after = _retry_after_seconds(e.response.headers.get("Retry-After"))

            if attempt < max_retries:
                delay = self._calculate_backoff(attempt)
                if retry_after is not None:
                    delay = min(max(delay, retry_after), self.max_delay)
                time.sleep(delay)

        self._failed_requests += 1
        if (
            isinstance(last_exception, httpx.HTTPStatusError)
            and last_exception.response.status_code == 429
        ):
            raise RateLimitError(
                "Rate limit exceeded",
                retry_after=None if retry_after is None else math.ceil(retry_after),
            )
        raise NetworkError(
            "Request failed after retries",
            retry_count=max_retries,
            cause=last_exception,
        )

    def _calculate_backoff(self, attempt: int) -> float:
        """Calculate exponential backoff delay with jitter.

        Args:
            attempt: The attempt number (0-indexed)

        Returns:
            Delay in seconds
        """
        # Exponential backoff: base_delay * 2^attempt
        delay = self.base_delay * (2**attempt)
        # Add random jitter (0-1 second)
        jitter = random.random()
        delay += jitter
        # Cap at max_delay
        return float(min(delay, self.max_delay))


def _retry_after_seconds(header: str | None) -> float | None:
    """Return the seconds that a Retry-After header asks for: a number or an HTTP date."""
    if not header:
        return None
    try:
        return max(float(int(header)), 0.0)
    except (ValueError, OverflowError):
        pass
    try:
        at = email.utils.parsedate_to_datetime(header)
    except (ValueError, OverflowError):
        return None
    if at.tzinfo is None:
        at = at.replace(tzinfo=datetime.timezone.utc)
    return max((at - datetime.datetime.now(datetime.timezone.utc)).total_seconds(), 0.0)


def _json_bytes(value: Any) -> bytes:
    """Encode value the way httpx encodes a json= request body.

    Like httpx, it refuses NaN and infinity: the server's JSON parser rejects them.
    """
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode()


def _encode_item(kind: str, item: dict[str, Any]) -> bytes | None:
    """Return the JSON bytes to send for item, or None when it cannot be encoded.

    An item that json cannot encode, or that holds a NUL character, is sent as a converted
    copy (see _json_safe_record). Only an item that still fails is dropped, with one log
    record, so the rest of the batch is still sent. An item too large to send even alone
    has its payload fields cut (see _cut_payloads), because the server would truncate them
    to 64 KiB anyway.
    """
    try:
        encoded: bytes | None = _json_bytes(item)
    except Exception:
        encoded = None
    try:
        # A false match on the literal text \u0000 costs one conversion and changes nothing.
        if encoded is None or _NUL_ESCAPE in encoded:
            item = _json_safe_record(kind, item)
            encoded = _json_bytes(item)
        if len(encoded) > _MAX_REQUEST_BYTES:
            encoded = _json_bytes(_cut_payloads(item))
    except Exception as e:
        logger.error("Continua: dropped 1 %s that cannot be encoded as JSON: %s", kind, e)
        return None
    return encoded


def _json_safe_record(kind: str, item: dict[str, Any]) -> dict[str, Any]:
    """Return a copy of item that json can encode (see _json_safe).

    A field that the server types as a number (see _NUMBER_FIELDS) stays a JSON number:
    a Decimal becomes a float, an object with __index__ an int, and anything else null.
    Text there would fail the whole request.
    """
    safe: dict[str, Any] = _json_safe(item, set())
    for field, integer in _NUMBER_FIELDS.get(kind, {}).items():
        if field in item:
            safe[field] = _json_number(item[field], integer)
    return safe


def _json_number(value: Any, integer: bool) -> int | float | None:
    """Return value as a finite JSON number, an int when integer is set, else None."""
    try:
        return operator.index(value)  # int, NumPy integer, anything with __index__
    except TypeError:
        pass
    try:
        number = float(value)  # Decimal, NumPy float
    except (TypeError, ValueError, OverflowError):
        return None
    if not math.isfinite(number):
        return None
    if integer:
        return int(number) if number.is_integer() else None
    return number


def _json_safe(value: Any, open_ids: set[int]) -> Any:
    """Return a copy of value that json can encode, for a record that failed to encode.

    - NaN and infinity become null, as in JavaScript's JSON.stringify.
    - A NUL character in a string or a key becomes U+FFFD. The server rejects a whole
      request with a NUL in any string. A lone surrogate also becomes U+FFFD.
    - datetime, date, and time become ISO 8601 text.
    - Decimal becomes its exact text. The server reads a JSON number as a 64-bit float.
      A field the server types as a number is the exception (see _json_safe_record).
    - bytes become their UTF-8 text, or "<bytes len=N>" when they are not UTF-8 or hold
      a NUL.
    - An exception becomes "TypeName: message". An Enum becomes its value.
    - A set becomes a list, sorted when its items can be sorted. A tuple becomes a list.
    - A dataclass or a Pydantic model becomes a dict of its fields.
    - A NumPy array or scalar becomes a list or a plain value: an object whose tolist()
      returns a plain list or tuple becomes that list, and an object whose item() returns
      a plain int, float, bool, str, or None becomes that value. Any other result is not
      used.
    - A dict key that json cannot use becomes str(key).
    - A container inside itself becomes "<circular reference>".
    - Anything else becomes str(value), or repr(value) when str() fails.

    open_ids holds the ids of the containers that the conversion is inside.
    """
    if isinstance(value, str):
        return _storable_text(value)
    if value is None or isinstance(value, int):
        return value
    if isinstance(value, float):
        return value if math.isfinite(value) else None
    if isinstance(value, (datetime.date, datetime.time)):
        return value.isoformat()
    if isinstance(value, decimal.Decimal):
        return str(value)
    if isinstance(value, (bytes, bytearray)):
        return _bytes_text(bytes(value))
    if isinstance(value, BaseException):
        return _exception_text(value)
    if isinstance(value, enum.Enum):
        return _json_safe(value.value, open_ids)
    if isinstance(value, (uuid.UUID, PurePath)):
        return _text(value)
    if id(value) in open_ids:
        return "<circular reference>"
    open_ids.add(id(value))
    try:
        return _json_safe_container(value, open_ids)
    finally:
        open_ids.discard(id(value))


def _json_safe_container(value: Any, open_ids: set[int]) -> Any:
    """Convert a value that can hold other values, see _json_safe."""
    if isinstance(value, Mapping):
        return {_json_key(key): _json_safe(entry, open_ids) for key, entry in value.items()}
    if isinstance(value, (list, tuple)):
        return [_json_safe(entry, open_ids) for entry in value]
    if isinstance(value, (set, frozenset)):
        entries = [_json_safe(entry, open_ids) for entry in value]
        try:
            return sorted(entries)
        except TypeError:
            return entries
    if dataclasses.is_dataclass(value) and not isinstance(value, type):
        fields = dataclasses.fields(value)
        return {field.name: _json_safe(getattr(value, field.name), open_ids) for field in fields}
    if isinstance(value, BaseModel):
        converted = _call(value, "model_dump")
        return _text(value) if converted is _FAILED else _json_safe(converted, open_ids)
    # A NumPy array has tolist(); a NumPy scalar has item(). Text would cut a long array.
    # Only a plain result is used, and never converted again: a mock answers every method
    # with another mock, which would repeat to the recursion limit.
    converted = _call(value, "tolist")
    if type(converted) in (list, tuple):
        return [_json_safe(entry, open_ids) for entry in converted]
    converted = _call(value, "item")
    if type(converted) in (int, float, bool, str, type(None)):
        return _json_safe(converted, open_ids)
    return _text(value)


# The result of _call when the method is missing or raises.
_FAILED = object()


def _call(value: Any, method: str) -> Any:
    """Return value.method(), or _FAILED when value has no such method or the call raises."""
    try:
        return getattr(value, method)()
    except Exception:
        return _FAILED


def _json_key(key: Any) -> Any:
    """Return key if json can use it as an object key, else str(key), see _storable_text."""
    if isinstance(key, str):
        return _storable_text(key)
    if key is None or isinstance(key, int):
        return key
    if isinstance(key, float) and math.isfinite(key):
        return key
    return _text(key)


def _storable_text(text: str) -> str:
    """Return text with each NUL character and each surrogate replaced by U+FFFD."""
    return _UNSTORABLE.sub("\ufffd", text)


def _bytes_text(value: bytes) -> str:
    """Return value as UTF-8 text, or a "<bytes len=N>" placeholder (see _json_safe)."""
    try:
        text = value.decode("utf-8")
    except UnicodeDecodeError:
        return f"<bytes len={len(value)}>"
    return f"<bytes len={len(value)}>" if "\x00" in text else text


def _exception_text(exc: BaseException) -> str:
    """Return "TypeName: message", or "TypeName" when the exception has no message."""
    message = _text(exc)
    return f"{type(exc).__name__}: {message}" if message else type(exc).__name__


def _text(value: Any) -> str:
    """Return str(value), else repr(value), else a placeholder. It never raises."""
    for convert in (str, repr):
        try:
            return _storable_text(convert(value))
        except Exception:
            pass
    return f"<unprintable {type(value).__name__}>"


def _cut_payloads(item: dict[str, Any]) -> dict[str, Any]:
    """Return a copy of item with each oversized field in _CUT_FIELDS cut.

    An object field keeps its type (see _cut_object); any other field becomes a text prefix.
    """
    cut = dict(item)
    for field in _CUT_FIELDS:
        if field not in cut or len(_json_bytes(cut[field])) <= _PAYLOAD_CUT_BYTES:
            continue
        value = cut[field]
        if field in _OBJECT_FIELDS and isinstance(value, dict):
            cut[field] = _cut_object(value)
        else:
            cut[field] = _cut_text(value)
    return cut


def _cut_text(value: Any) -> str:
    """Return a prefix of a string, or of any other value's JSON text."""
    encoded = value.encode() if isinstance(value, str) else _json_bytes(value)
    return encoded[:_PAYLOAD_CUT_BYTES].decode("utf-8", errors="ignore")


def _cut_object(value: dict[str, Any]) -> dict[str, Any]:
    """Cut each oversized entry to a text prefix, then keep entries, in order, while they fit.

    An entry that does not fit is skipped, not the rest, so a small key such as an event's
    semantic "key" after a large one is kept.
    """
    cut: dict[str, Any] = {}
    size = len(b"{}")
    for key, entry in value.items():
        if len(_json_bytes(entry)) > _PAYLOAD_CUT_BYTES:
            entry = _cut_text(entry)
        entry_size = len(_json_bytes({key: entry})) - len(b"{}") + len(b",")
        if size + entry_size > _OBJECT_CUT_BYTES:
            continue
        cut[key] = entry
        size += entry_size
    return cut


def _pack(
    items: Iterable[tuple[str, dict[str, Any]]], max_items: int
) -> Iterator[list[tuple[str, bytes]]]:
    """Encode items (see _encode_item) and group them, in order, into chunks of at most
    max_items whose encoded size stays under _MAX_REQUEST_BYTES. The server refuses a whole
    request for one invalid item, so a request must not hold a long queue.
    """
    chunk: list[tuple[str, bytes]] = []
    chunk_bytes = 0
    for kind, item in items:
        encoded = _encode_item(kind, item)
        if encoded is None:
            continue
        full = len(chunk) >= max_items or chunk_bytes + len(encoded) > _MAX_REQUEST_BYTES
        if chunk and full:
            yield chunk
            chunk, chunk_bytes = [], 0
        chunk.append((kind, encoded))
        chunk_bytes += len(encoded) + 1  # the comma between array items
    if chunk:
        yield chunk


def _request_body(chunk: list[tuple[str, bytes]]) -> bytes:
    """Join encoded items into one ingest request body with a new batch_key.

    The body holds the bytes that _pack measured, so nothing is encoded twice.
    """
    fields = [b'"batch_key":' + _json_bytes(str(uuid.uuid4()))]
    for kind in ("traces", "spans", "events"):
        items = [encoded for item_kind, encoded in chunk if item_kind == kind]
        if items:
            fields.append(_json_bytes(kind) + b":[" + b",".join(items) + b"]")
    return b"{" + b",".join(fields) + b"}"
