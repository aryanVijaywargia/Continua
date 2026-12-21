"""Tests for trace context and decorators."""

from datetime import timedelta

import pytest

from continua import Continua, trace
from continua.trace import TraceContext, get_current_trace
from tests.support import (
    CLOCK_WALL_START,
    install_stepping_back_clock,
    parse_rfc3339_timestamp,
)


def test_trace_context_basic():
    """Test basic trace context creation and lifecycle."""
    with TraceContext(name="test_trace") as ctx:
        assert ctx.name == "test_trace"
        assert ctx.trace_id is not None
        assert ctx.status == "running"
        assert get_current_trace() is ctx

    assert ctx.status == "completed"
    assert ctx.end_time is not None
    assert get_current_trace() is None


def test_trace_context_with_metadata():
    """Test trace context with metadata."""
    with TraceContext(
        name="test_trace",
        session_id="session-123",
        user_id="user-456",
        tags=["test", "unit"],
        metadata={"key": "value"},
    ) as ctx:
        ctx.set_input({"query": "test"})
        ctx.set_output({"response": "result"})
        ctx.set_metadata("extra", "data")

    assert ctx.session_id == "session-123"
    assert ctx.user_id == "user-456"
    assert ctx.tags == ["test", "unit"]
    assert ctx.metadata == {"key": "value", "extra": "data"}
    assert ctx._input == {"query": "test"}
    assert ctx._output == {"response": "result"}


def test_trace_context_on_exception():
    """Test trace context marks as failed on exception."""
    try:
        with TraceContext(name="failing_trace") as ctx:
            raise ValueError("Test error")
    except ValueError:
        pass

    assert ctx.status == "failed"


def test_trace_decorator():
    """Test the @trace decorator."""
    @trace()
    def my_function():
        current = get_current_trace()
        assert current is not None
        assert current.name == "my_function"
        return "result"

    result = my_function()
    assert result == "result"


def test_trace_decorator_with_name():
    """Test the @trace decorator with custom name."""
    @trace(name="custom_name", tags=["test"])
    def my_function():
        current = get_current_trace()
        assert current.name == "custom_name"
        assert current.tags == ["test"]
        return 42

    result = my_function()
    assert result == 42


class _RecordingClient:
    def __init__(self) -> None:
        self.traces: list[dict] = []

    def add_trace(self, trace_data: dict) -> None:
        self.traces.append(trace_data)


def test_trace_end_time_survives_wall_clock_step_back(monkeypatch: pytest.MonkeyPatch) -> None:
    """A wall clock that steps back mid-trace still yields end_time >= start_time."""
    install_stepping_back_clock(monkeypatch, "continua.trace")
    recorder = _RecordingClient()
    monkeypatch.setattr(Continua, "_instance", recorder)

    with TraceContext(name="clock_step_back"):
        pass

    end = recorder.traces[-1]
    start_time = parse_rfc3339_timestamp(end["start_time"])
    end_time = parse_rfc3339_timestamp(end["end_time"])
    assert start_time == CLOCK_WALL_START
    assert end_time >= start_time
    assert end_time - start_time == timedelta(seconds=0.25)


def test_input_set_inside_the_block_is_sent(monkeypatch: pytest.MonkeyPatch) -> None:
    """The start record goes out before set_input, so the end record has the input."""
    recorder = _RecordingClient()
    monkeypatch.setattr(Continua, "_instance", recorder)

    with TraceContext(name="late_input") as ctx:
        ctx.set_input({"query": "test"})

    start, end = recorder.traces
    assert "input" not in start
    assert end["input"] == {"query": "test"}


def test_end_record_has_no_input_when_none_was_set(monkeypatch: pytest.MonkeyPatch) -> None:
    """An absent input stays absent, so it cannot replace a stored one."""
    recorder = _RecordingClient()
    monkeypatch.setattr(Continua, "_instance", recorder)

    with TraceContext(name="no_input"):
        pass

    assert all("input" not in record for record in recorder.traces)


def test_input_set_before_the_block_is_sent_once(monkeypatch: pytest.MonkeyPatch) -> None:
    """The end record does not repeat an input that the start record has."""
    recorder = _RecordingClient()
    monkeypatch.setattr(Continua, "_instance", recorder)

    ctx = TraceContext(name="early_input")
    ctx.set_input({"query": "test"})
    with ctx:
        pass

    start, end = recorder.traces
    assert start["input"] == {"query": "test"}
    assert "input" not in end


def test_input_set_again_inside_the_block_is_sent(monkeypatch: pytest.MonkeyPatch) -> None:
    """A new input inside the block replaces the one that the start record has."""
    recorder = _RecordingClient()
    monkeypatch.setattr(Continua, "_instance", recorder)

    ctx = TraceContext(name="new_input")
    ctx.set_input({"query": "first"})
    with ctx:
        ctx.set_input({"query": "second"})

    start, end = recorder.traces
    assert start["input"] == {"query": "first"}
    assert end["input"] == {"query": "second"}
