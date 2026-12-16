"""Span context and helper for tracing individual operations."""

from __future__ import annotations

import threading
import traceback
import uuid
from contextvars import ContextVar
from datetime import datetime, timedelta, timezone
from time import monotonic
from typing import Any, Literal

from .client import _exception_text, _get_client_if_initialized
from .trace import get_current_trace

# Context variable for the current span
_current_span: ContextVar[SpanContext | None] = ContextVar(
    "current_span", default=None
)

SpanKind = Literal[
    "llm",
    "tool",
    "agent",
    "chain",
    "retrieval",
    "embedding",
    "generation",
    "evaluator",
    "guardrail",
    "default",
]
_MAX_EVENT_SEQUENCE = 2_147_483_647
# The server rejects the whole batch when a span carries a token count outside
# 0..1e12, so a bad count is refused where it is set.
_MAX_TOKEN_COUNT = 1_000_000_000_000


# The same holds for a cost outside 0..999999.999999, the range of the server's
# NUMERIC(12,6) span cost.
_MAX_COST = 999_999.999999


def _check_token_counts(**counts: int | None) -> None:
    for name, value in counts.items():
        if value is not None and not 0 <= value <= _MAX_TOKEN_COUNT:
            raise ValueError(f"{name} must be between 0 and {_MAX_TOKEN_COUNT}, got {value}")


def _check_cost(cost: float | None) -> None:
    if cost is not None and not 0 <= cost <= _MAX_COST:
        raise ValueError(f"cost must be between 0 and {_MAX_COST}, got {cost}")


def get_current_span() -> SpanContext | None:
    """Get the current span context, if any."""
    return _current_span.get()


class SpanContext:
    """Context manager for a span within a trace.

    Tracks an individual operation (LLM call, tool use, etc.) within a trace.

    Example:
        with span("openai_call", kind="llm") as s:
            s.set_input({"messages": [...]})
            response = openai.chat.completions.create(...)
            s.set_output(response.model_dump())
            s.set_tokens(prompt=100, completion=50)
    """

    def __init__(
        self,
        name: str,
        *,
        kind: SpanKind = "default",
        metadata: dict[str, Any] | None = None,
    ) -> None:
        """Create a new span context.

        Args:
            name: Name of the span
            kind: Type of operation (llm, tool, agent, etc.)
            metadata: Optional metadata dictionary
        """
        self.span_id = str(uuid.uuid4())
        self.name = name
        self.kind = kind
        self.metadata = metadata or {}
        self.start_time = datetime.now(timezone.utc)
        # end_time is start_time plus monotonic elapsed time, so a wall clock that
        # steps back (NTP, VM resume) never gives end_time before start_time.
        self._start_monotonic = monotonic()
        self.end_time: datetime | None = None
        self.status = "running"
        self.status_message: str | None = None

        # Get trace and parent span from context
        trace = get_current_trace()
        self.trace_id = trace.trace_id if trace else None

        parent = _current_span.get()
        self.parent_span_id = parent.span_id if parent else None

        # Metrics
        self._input: Any | None = None
        self._output: Any | None = None
        self._model: str | None = None
        self._provider: str | None = None
        self._prompt_tokens: int | None = None
        self._completion_tokens: int | None = None
        self._total_tokens: int | None = None
        self._total_cost: float | None = None
        self._event_seq = 0
        self._event_lock = threading.Lock()
        self._implicit_llm_effect_emitted = False
        self._implicit_tool_effect_emitted = False

        self._token: Any = None

    def set_input(self, value: Any) -> None:
        """Set the span input."""
        self._input = value

    def set_output(self, value: Any) -> None:
        """Set the span output."""
        self._output = value

    def set_model(self, model: str, provider: str | None = None) -> None:
        """Set the model used in this span."""
        self._model = model
        self._provider = provider

    def set_tokens(
        self,
        *,
        prompt: int | None = None,
        completion: int | None = None,
        total: int | None = None,
    ) -> None:
        """Set token counts for this span.

        At least one directional field (`prompt` or `completion`) must be provided.
        `total` is retained as a local helper value and is not sent to the server.
        """
        if total is not None and prompt is None and completion is None:
            raise ValueError(
                "set_tokens(total=...) without prompt/completion is unsupported; "
                "provide prompt and/or completion tokens",
            )
        _check_token_counts(prompt=prompt, completion=completion, total=total)
        self._prompt_tokens = prompt
        self._completion_tokens = completion
        self._total_tokens = total or ((prompt or 0) + (completion or 0))

    def set_cost(self, cost: float) -> None:
        """Set the cost for this span, from 0 to 999999.999999."""
        _check_cost(cost)
        self._total_cost = cost

    def set_metadata(self, key: str, value: Any) -> None:
        """Set a metadata value."""
        self.metadata[key] = value

    def set_error(self, message: str | BaseException) -> None:
        """Mark this span as failed with an error message.

        An exception is stored as "TypeName: message".
        """
        self.status = "failed"
        if isinstance(message, BaseException):
            message = _exception_text(message)
        self.status_message = message

    def set_llm_response(
        self,
        model: str,
        messages: Any,
        response: Any,
        tokens_in: int | None = None,
        tokens_out: int | None = None,
        *,
        provider: str | None = None,
        cost: float | None = None,
        emit_effect: bool = True,
    ) -> None:
        """Set LLM call details on this span.

        Args:
            model: The model name (e.g., "gpt-4", "claude-3-opus")
            messages: The input messages/prompt
            response: The LLM response
            tokens_in: Number of input/prompt tokens
            tokens_out: Number of output/completion tokens
            provider: Optional provider name (e.g., "openai", "anthropic")
            cost: Optional cost in USD
            emit_effect: Emit an implicit effect event the first time this
                helper is used on the span
        """
        _check_token_counts(tokens_in=tokens_in, tokens_out=tokens_out)
        _check_cost(cost)
        self._model = model
        self._provider = provider
        self._input = messages
        self._output = response
        self._prompt_tokens = tokens_in
        self._completion_tokens = tokens_out
        if tokens_in is not None or tokens_out is not None:
            self._total_tokens = (tokens_in or 0) + (tokens_out or 0)
        if cost is not None:
            self._total_cost = cost
        if emit_effect:
            self._emit_implicit_effect(
                flag_name="_implicit_llm_effect_emitted",
                effect_kind="model_call",
                has_external_side_effect=False,
                message=f"Model call: {model}",
            )

    def set_tool_call(
        self,
        tool_name: str,
        arguments: Any,
        result: Any,
        *,
        has_external_side_effect: bool = True,
        emit_effect: bool = True,
    ) -> None:
        """Set tool call details on this span.

        Args:
            tool_name: Name of the tool being called
            arguments: The tool arguments/input
            result: The tool execution result
            has_external_side_effect: Whether the tool can mutate external
                state
            emit_effect: Emit an implicit effect event the first time this
                helper is used on the span
        """
        self.name = tool_name  # Override span name with tool name
        self._input = arguments
        self._output = result
        if emit_effect:
            self._emit_implicit_effect(
                flag_name="_implicit_tool_effect_emitted",
                effect_kind="tool_call",
                has_external_side_effect=has_external_side_effect,
                message=f"Tool call: {tool_name}",
            )

    def log(
        self,
        message: str,
        level: str = "info",
        payload: dict[str, Any] | None = None,
    ) -> None:
        """Log a message as an event on this span.

        Args:
            message: The log message
            level: Log level ("debug", "info", "warning", "error")
            payload: Optional additional data
        """
        self._record_event(
            event_type="log",
            level=level,
            message=message,
            payload=payload,
        )

    def error(
        self,
        message: str,
        payload: dict[str, Any] | None = None,
    ) -> None:
        """Emit an explicit error event for this span."""
        self._record_event(
            event_type="error",
            level="error",
            message=message,
            payload=payload,
        )

    def exception(
        self,
        exc: BaseException,
        payload: dict[str, Any] | None = None,
    ) -> None:
        """Capture an exception and attach structured exception details."""
        exception_payload = dict(payload or {})
        exception_payload.update(
            {
                "exception_type": type(exc).__name__,
                "exception_message": str(exc),
                "traceback": "".join(
                    traceback.format_exception(type(exc), exc, exc.__traceback__)
                ),
            }
        )

        self._record_event(
            event_type="exception",
            level="error",
            message=str(exc),
            payload=exception_payload,
        )

    def metric(
        self,
        name: str,
        value: int | float,
        unit: str | None = None,
        payload: dict[str, Any] | None = None,
    ) -> None:
        """Emit a structured metric event for this span."""
        metric_payload = dict(payload or {})
        metric_payload.update(
            {
                "metric_name": name,
                "metric_value": value,
            }
        )
        if unit is not None:
            metric_payload["metric_unit"] = unit

        self._record_event(
            event_type="metric",
            level="info",
            payload=metric_payload,
        )

    def state_change(
        self,
        key: str,
        old_value: Any,
        new_value: Any,
        namespace: str | None = None,
        message: str | None = None,
    ) -> None:
        """Emit a structured state change event for this span.

        Args:
            key: State field name that changed.
            old_value: Previous value before the transition.
            new_value: New value after the transition.
            namespace: Optional grouping namespace for related state keys.
            message: Optional human-readable summary shown in generic timeline fallbacks.

        Returns:
            None.

        Example:
            with span("validate_order") as s:
                s.state_change(
                    "status",
                    "pending",
                    "approved",
                    namespace="order",
                    message="Order approved after validation",
                )
        """
        payload: dict[str, Any] = {
            "key": key,
            "old_value": old_value,
            "new_value": new_value,
        }
        if namespace is not None:
            payload["namespace"] = namespace

        self._record_event(
            event_type="state_change",
            level="info",
            message=message,
            payload=payload,
        )

    def decision(
        self,
        question: str,
        chosen: Any,
        alternatives: list[Any] | None = None,
        reasoning: str | None = None,
        message: str | None = None,
    ) -> None:
        """Emit a structured decision event for this span.

        Args:
            question: The question or branch point being evaluated.
            chosen: The selected answer, option, or branch outcome.
            alternatives: Optional rejected options considered alongside the choice.
            reasoning: Optional explanation for why the choice was made.
            message: Optional human-readable summary shown in generic timeline fallbacks.

        Returns:
            None.

        Example:
            with span("route_request") as s:
                s.decision(
                    "Which model should handle the request?",
                    "gpt-4.1",
                    alternatives=["gpt-4o-mini", "gpt-4.1"],
                    reasoning="Escalated for higher quality on refund requests",
                    message="Escalated to a higher-capability model",
                )
        """
        payload: dict[str, Any] = {
            "question": question,
            "chosen": chosen,
        }
        if alternatives is not None:
            payload["alternatives"] = alternatives
        if reasoning is not None:
            payload["reasoning"] = reasoning

        self._record_event(
            event_type="decision",
            level="info",
            message=message,
            payload=payload,
        )

    def effect(
        self,
        kind: str,
        *,
        has_external_side_effect: bool,
        effect_id: str | None = None,
        idempotent: bool | None = None,
        idempotency_key: str | None = None,
        message: str | None = None,
        payload: dict[str, Any] | None = None,
        level: str = "info",
    ) -> None:
        """Emit a structured effect event for this span."""
        self._require_non_empty_string("kind", kind)
        effect_payload = self._merge_reserved_payload(
            payload,
            reserved_fields={
                "effect_kind": kind,
                "has_external_side_effect": has_external_side_effect,
                "effect_id": effect_id,
                "idempotent": idempotent,
                "idempotency_key": idempotency_key,
            },
            empty_string_keys=frozenset({"effect_id", "idempotency_key"}),
        )

        self._record_event(
            event_type="effect",
            level=level,
            message=message or f"Effect: {self._normalize_event_label(kind)}",
            payload=effect_payload,
        )

    def wait(
        self,
        kind: str,
        *,
        phase: str,
        resolution: str | None = None,
        wait_id: str | None = None,
        message: str | None = None,
        payload: dict[str, Any] | None = None,
        level: str = "info",
    ) -> None:
        """Emit a structured wait event for this span."""
        self._require_non_empty_string("kind", kind)
        self._require_non_empty_string("phase", phase)
        wait_payload = self._merge_reserved_payload(
            payload,
            reserved_fields={
                "wait_kind": kind,
                "phase": phase,
                "wait_id": wait_id,
                "resolution": resolution,
            },
            empty_string_keys=frozenset({"wait_id"}),
        )
        phase_label = self._normalize_event_label(phase).capitalize()

        self._record_event(
            event_type="wait",
            level=level,
            message=message or f"{phase_label} wait: {self._normalize_event_label(kind)}",
            payload=wait_payload,
        )

    def snapshot_marker(
        self,
        label: str,
        *,
        marker_kind: str = "milestone",
        payload: dict[str, Any] | None = None,
        message: str | None = None,
    ) -> None:
        """Emit a debugger milestone marker for this span.

        Args:
            label: Human-facing label shown in milestone timeline previews.
            marker_kind: Marker category used for compact semantic grouping.
            payload: Optional additional structured data merged with marker fields.
            message: Optional generic timeline fallback summary. Defaults to ``label``.

        Returns:
            None.

        Example:
            with span("checkout_flow") as s:
                s.snapshot_marker(
                    "Inventory reserved",
                    marker_kind="phase",
                    payload={"reservation_id": "res-42"},
                )
        """
        self._require_non_empty_string("label", label)
        self._require_non_empty_string("marker_kind", marker_kind)
        marker_payload = self._merge_reserved_payload(
            payload,
            reserved_fields={
                "marker_kind": marker_kind,
                "label": label,
            },
            empty_string_keys=frozenset(),
        )

        self._record_event(
            event_type="snapshot_marker",
            level="info",
            message=label if message is None else message,
            payload=marker_payload,
        )

    def __enter__(self) -> SpanContext:
        """Enter the span context."""
        self._token = _current_span.set(self)
        self._send_span_start()
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: Any,
    ) -> None:
        """Exit the span context."""
        self.end_time = self.start_time + timedelta(seconds=monotonic() - self._start_monotonic)
        if exc_type is not None:
            self.status = "failed"
            self.status_message = str(exc_val)
        elif self.status == "running":
            self.status = "completed"
        self._send_span_end()
        _current_span.reset(self._token)

    def _build_span_data(self) -> dict[str, Any]:
        """Build the span data dictionary."""
        if self.trace_id is None:
            return {}

        data: dict[str, Any] = {
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "name": self.name,
            "type": self.kind,
            "status": self.status,
            "start_time": self.start_time.isoformat(),
        }

        if self.parent_span_id:
            data["parent_span_id"] = self.parent_span_id
        if self.end_time:
            data["end_time"] = self.end_time.isoformat()
        if self.status_message:
            data["status_message"] = self.status_message
        if self._input is not None:
            data["input"] = self._input
        if self._output is not None:
            data["output"] = self._output
        if self._model:
            data["model"] = self._model
        if self._provider:
            data["provider"] = self._provider
        if self._prompt_tokens is not None:
            data["prompt_tokens"] = self._prompt_tokens
        if self._completion_tokens is not None:
            data["completion_tokens"] = self._completion_tokens
        if self._total_cost is not None:
            data["total_cost"] = self._total_cost
        if self.metadata:
            data["metadata"] = self.metadata

        return data

    def _send_span_start(self) -> None:
        """Send the span start event."""
        if self.trace_id is None:
            return
        client = _get_client_if_initialized()
        if client is None:
            return
        client.add_span(self._build_span_data())

    def _send_span_end(self) -> None:
        """Send the span end event."""
        if self.trace_id is None:
            return
        client = _get_client_if_initialized()
        if client is None:
            return
        client.add_span(self._build_span_data())

    def _record_event(
        self,
        *,
        event_type: str,
        level: str,
        message: str | None = None,
        payload: dict[str, Any] | None = None,
    ) -> bool:
        """Queue a structured event for this span."""
        if self.trace_id is None:
            return False

        client = _get_client_if_initialized()
        if client is None:
            return False

        with self._event_lock:
            if self._event_seq >= _MAX_EVENT_SEQUENCE:
                raise OverflowError(
                    f"event sequence exceeds int32 maximum of {_MAX_EVENT_SEQUENCE}"
                )
            self._event_seq += 1
            sequence = self._event_seq
            event_ts = self._format_event_ts(datetime.now(timezone.utc))

        event_data: dict[str, Any] = {
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "event_type": event_type,
            "level": level,
            "event_ts": event_ts,
            "sequence": sequence,
        }
        if message is not None:
            event_data["message"] = message
        if payload is not None:
            event_data["payload"] = payload
        client.add_event(event_data)
        return True

    def _emit_implicit_effect(
        self,
        *,
        flag_name: str,
        effect_kind: str,
        has_external_side_effect: bool,
        message: str,
    ) -> None:
        """Emit an implicit effect event once per helper type per span."""
        with self._event_lock:
            if getattr(self, flag_name):
                return
            setattr(self, flag_name, True)

        try:
            emitted = self._record_event(
                event_type="effect",
                level="info",
                message=message,
                payload={
                    "effect_kind": effect_kind,
                    "has_external_side_effect": has_external_side_effect,
                },
            )
        except Exception:
            with self._event_lock:
                setattr(self, flag_name, False)
            raise

        if emitted:
            return

        with self._event_lock:
            setattr(self, flag_name, False)

    @staticmethod
    def _format_event_ts(value: datetime) -> str:
        """Format datetimes as RFC 3339 UTC strings with microsecond precision."""
        return value.astimezone(timezone.utc).isoformat(timespec="microseconds").replace(
            "+00:00",
            "Z",
        )

    @staticmethod
    def _normalize_event_label(value: str) -> str:
        """Normalize event labels for human-readable default messages."""
        return value.replace("_", " ")

    @staticmethod
    def _require_non_empty_string(field_name: str, value: str) -> None:
        """Reject empty semantic identifiers while allowing new vocabularies."""
        if value == "":
            raise ValueError(f"{field_name} must be a non-empty string")

    @staticmethod
    def _merge_reserved_payload(
        payload: dict[str, Any] | None,
        *,
        reserved_fields: dict[str, Any],
        empty_string_keys: frozenset[str],
    ) -> dict[str, Any]:
        """Copy caller payload and overlay helper-owned semantic fields."""
        merged_payload = dict(payload or {})
        for key, value in reserved_fields.items():
            if value is None or (key in empty_string_keys and value == ""):
                merged_payload.pop(key, None)
                continue
            merged_payload[key] = value
        return merged_payload


def span(
    name: str,
    *,
    kind: SpanKind = "default",
    metadata: dict[str, Any] | None = None,
) -> SpanContext:
    """Create a span context manager.

    Args:
        name: Name of the span
        kind: Type of operation (llm, tool, agent, etc.)
        metadata: Optional metadata dictionary

    Returns:
        A SpanContext that can be used as a context manager

    Example:
        with span("openai_call", kind="llm") as s:
            s.set_input({"prompt": "..."})
            result = call_openai()
            s.set_output(result)
    """
    return SpanContext(name, kind=kind, metadata=metadata)
