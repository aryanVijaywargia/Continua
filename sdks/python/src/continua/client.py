"""Continua client for sending traces to the server."""

from __future__ import annotations

import atexit
import dataclasses
import datetime
import decimal
import enum
import json
import logging
import math
import random
import time
import uuid
from collections.abc import Iterable, Iterator, Mapping
from pathlib import PurePath
from typing import Any

import httpx
from pydantic import BaseModel

from ._connection import resolve_connection
from .batch import BatchQueue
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

# The server answers 413 to an ingest body over 5 MiB (internal/api/server.go MaxBodySize).
# Requests are packed to 4 MiB, so JSON framing and encoder differences stay under it.
_MAX_REQUEST_BYTES = 4 * 1024 * 1024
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


def _module_shutdown() -> None:
    """Module-level shutdown handler called once at exit."""
    global _current_client
    if _current_client is not None:
        _current_client._do_shutdown()
        _current_client = None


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
    ) -> None:
        """Create a new Continua client.

        Args:
            endpoint: Server URL. Defaults to CONTINUA_ENDPOINT, else
                http://localhost:8080
            project: Project name, sent as X-Continua-Project. Defaults to
                CONTINUA_PROJECT, else the server's "default" project
            token: Bearer token for a server with CONTINUA_AUTH_TOKEN set.
                Defaults to CONTINUA_AUTH_TOKEN
            batch_size: Maximum items before auto-flush
            flush_interval: Seconds between auto-flushes
            max_retries: Maximum retry attempts for transient errors
            base_delay: Base delay for exponential backoff (seconds)
            max_delay: Maximum delay between retries (seconds)
        """
        global _current_client, _atexit_registered

        self.endpoint, headers = resolve_connection(endpoint, project, token)
        self.max_retries = max_retries
        self.base_delay = base_delay
        self.max_delay = max_delay

        self._client = httpx.Client(
            base_url=self.endpoint,
            headers=headers,
            timeout=30.0,
        )
        self._batch = BatchQueue(
            flush_callback=self._send_batch,
            batch_size=batch_size,
            flush_interval=flush_interval,
        )
        self._batch.start()

        # Register module-level shutdown handler once
        _current_client = self
        if not _atexit_registered:
            atexit.register(_module_shutdown)
            _atexit_registered = True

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

    def flush(self) -> None:
        """Flush all pending items immediately."""
        self._batch.flush()

    def ingest(
        self,
        *,
        traces: list[dict[str, Any]] | None = None,
        spans: list[dict[str, Any]] | None = None,
        events: list[dict[str, Any]] | None = None,
        flush: bool = False,
    ) -> None:
        """Add traces, spans, and events to the batch queue for ingestion.

        This method adds items to the batch queue, which will be flushed
        automatically based on batch_size and flush_interval settings.
        Use flush=True for immediate send (useful for dev scripts).

        Args:
            traces: List of trace dictionaries to ingest
            spans: List of span dictionaries to ingest
            events: List of event dictionaries to ingest
            flush: If True, flush immediately after adding items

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
            self._batch.add_trace(trace)
        for span in spans or []:
            self._batch.add_span(span)
        for event in events or []:
            self._batch.add_event(event)

        if flush:
            self.flush()

    def shutdown(self) -> None:
        """Shutdown the client gracefully."""
        global _current_client
        self._do_shutdown()
        if _current_client is self:
            _current_client = None

    def _do_shutdown(self) -> None:
        """Internal shutdown logic."""
        self._batch.shutdown()
        self._client.close()

    def _send_batch(
        self,
        traces: list[dict[str, Any]],
        spans: list[dict[str, Any]],
        events: list[dict[str, Any]],
    ) -> None:
        """Send queued items in requests that each fit under the server body limit."""
        items = (
            [("traces", item) for item in traces]
            + [("spans", item) for item in spans]
            + [("events", item) for item in events]
        )
        for chunk in _pack_by_size(items):
            self._send_chunk(chunk)

    def _send_chunk(self, chunk: list[tuple[str, dict[str, Any]]]) -> None:
        """Send one ingest request, splitting it again if the server answers 413."""
        payload: dict[str, Any] = {"batch_key": str(uuid.uuid4())}
        for kind, item in chunk:
            payload.setdefault(kind, []).append(item)

        try:
            self._send_with_retry("/v1/ingest", payload)
        except (AuthenticationError, ValidationError, RateLimitError, NetworkError) as e:
            cause = e.__cause__
            too_large = (
                isinstance(cause, httpx.HTTPStatusError) and cause.response.status_code == 413
            )
            if too_large and len(chunk) > 1:
                middle = len(chunk) // 2
                self._send_chunk(chunk[:middle])
                self._send_chunk(chunk[middle:])
                return
            # Log but don't raise - we don't want to crash the application
            dropped = ", ".join(
                f"{len(payload.get(kind, []))} {kind}" for kind in ("traces", "spans", "events")
            )
            logger.error("Continua: dropped %s: %s", dropped, e)

    def _send_with_retry(self, path: str, payload: dict[str, Any]) -> httpx.Response:
        """POST payload to path, with exponential backoff retry.

        Args:
            path: API path to call
            payload: JSON body to send

        Returns:
            The successful response

        Raises:
            AuthenticationError: On 401 (no retry)
            RateLimitError: On 429 (no retry in this version)
            ValidationError: On 400 (no retry)
            NetworkError: After all retries exhausted
        """
        last_exception: Exception | None = None

        for attempt in range(self.max_retries + 1):
            try:
                response = self._client.post(path, json=payload)

                # Handle specific HTTP error codes
                if response.status_code == 401:
                    raise AuthenticationError()

                if response.status_code == 429:
                    retry_after = response.headers.get("Retry-After")
                    retry_seconds = int(retry_after) if retry_after else None
                    raise RateLimitError(
                        "Rate limit exceeded", retry_after=retry_seconds
                    )

                if response.status_code == 400:
                    try:
                        error_body = response.json()
                        details = error_body.get("message", str(error_body))
                    except Exception:
                        details = response.text
                    raise ValidationError("Request validation failed", details=details)

                response.raise_for_status()
                return response

            except (AuthenticationError, RateLimitError, ValidationError):
                # Don't retry these errors
                raise

            except (httpx.ConnectError, httpx.TimeoutException) as e:
                # Transient errors - retry with backoff
                last_exception = e
                if attempt < self.max_retries:
                    delay = self._calculate_backoff(attempt)
                    time.sleep(delay)
                continue

            except httpx.HTTPStatusError as e:
                # 5xx errors - retry with backoff
                if e.response.status_code >= 500:
                    last_exception = e
                    if attempt < self.max_retries:
                        delay = self._calculate_backoff(attempt)
                        time.sleep(delay)
                    continue
                # Other HTTP errors - don't retry
                raise NetworkError(
                    f"HTTP error {e.response.status_code}",
                    retry_count=attempt,
                    cause=e,
                )

        # All retries exhausted
        raise NetworkError(
            "Request failed after retries",
            retry_count=self.max_retries,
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


def _json_bytes(value: Any) -> bytes:
    """Encode value the way httpx encodes a json= request body.

    Like httpx, it refuses NaN and infinity: the server's JSON parser rejects them.
    """
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode()


def _encode_item(kind: str, item: dict[str, Any]) -> tuple[dict[str, Any], int] | None:
    """Return item and its encoded size, or None when it cannot be encoded.

    An item that json cannot encode is replaced by a converted copy (see _json_safe). Only
    an item that still fails is dropped, with one log record, so the rest of the batch is
    still sent.
    """
    try:
        return item, len(_json_bytes(item))
    except Exception:
        pass
    try:
        safe = _json_safe(item, set())
        return safe, len(_json_bytes(safe))
    except Exception as e:
        logger.error("Continua: dropped 1 %s that cannot be encoded as JSON: %s", kind, e)
        return None


def _json_safe(value: Any, open_ids: set[int]) -> Any:
    """Return a copy of value that json can encode, for a record that failed to encode.

    - NaN and infinity become null, as in JavaScript's JSON.stringify. Text would fail
      the server's validation of a numeric field such as total_cost.
    - datetime, date, and time become ISO 8601 text.
    - Decimal becomes its exact text. The server reads a JSON number as a 64-bit float.
    - bytes become their UTF-8 text, or "<bytes len=N>" when they are not UTF-8 or hold
      a NUL. The server rejects a whole request with a NUL in any string.
    - An exception becomes "TypeName: message". An Enum becomes its value.
    - A set becomes a list, sorted when its items can be sorted. A tuple becomes a list.
    - A dataclass or a Pydantic model becomes a dict of its fields.
    - A dict key that json cannot use becomes str(key).
    - A container inside itself becomes "<circular reference>".
    - Anything else becomes str(value), or repr(value) when str() fails.

    open_ids holds the ids of the containers that the conversion is inside.
    """
    if value is None or isinstance(value, (str, int)):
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
        return str(value)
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
        return _json_safe(value.model_dump(), open_ids)
    return _text(value)


def _json_key(key: Any) -> Any:
    """Return key if json can use it as an object key, else str(key)."""
    if key is None or isinstance(key, (str, int)):
        return key
    if isinstance(key, float) and math.isfinite(key):
        return key
    return _text(key)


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
            return convert(value)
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


def _pack_by_size(
    items: Iterable[tuple[str, dict[str, Any]]],
) -> Iterator[list[tuple[str, dict[str, Any]]]]:
    """Group items, in order, into chunks whose encoded size stays under _MAX_REQUEST_BYTES.

    An item that json cannot encode is sent as a converted copy, or dropped when even that
    fails (see _encode_item). An item too large to send even alone has its payload fields
    cut first (see _cut_payloads), because the server would truncate them to 64 KiB anyway.
    """
    chunk: list[tuple[str, dict[str, Any]]] = []
    chunk_bytes = 0
    for kind, item in items:
        encoded = _encode_item(kind, item)
        if encoded is None:
            continue
        item, size = encoded
        if size > _MAX_REQUEST_BYTES:
            item = _cut_payloads(item)
            size = len(_json_bytes(item))
        if chunk and chunk_bytes + size > _MAX_REQUEST_BYTES:
            yield chunk
            chunk, chunk_bytes = [], 0
        chunk.append((kind, item))
        chunk_bytes += size + 1  # the comma between array items
    if chunk:
        yield chunk
