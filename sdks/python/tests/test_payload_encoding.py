"""Values that json cannot encode are converted, and never cost the rest of the batch (#640)."""

from __future__ import annotations

import enum
import json
import logging
import uuid
from collections.abc import Iterator, Mapping
from dataclasses import dataclass
from datetime import date, datetime, time, timezone
from decimal import Decimal
from pathlib import PurePosixPath
from typing import Any
from unittest.mock import MagicMock

import httpx
import pytest
from pydantic import BaseModel

from continua import Continua, span, trace
from continua.trace import TraceContext

WHEN = datetime(2026, 12, 15, 10, 30, tzinfo=timezone.utc)


class Color(enum.Enum):
    RED = "red"


@dataclass
class Doc:
    title: str
    created: datetime


class Item(BaseModel):
    name: str
    when: datetime


class BrokenModel(BaseModel):
    name: str

    def model_dump(self, *args: Any, **kwargs: Any) -> dict[str, Any]:
        raise RuntimeError("cannot dump")


class FakeArray:
    """Like a NumPy array: tolist() gives Python values, and str() shortens a long one."""

    def __init__(self, values: list[Any]) -> None:
        self.values = values

    def tolist(self) -> list[Any]:
        return list(self.values)

    def __str__(self) -> str:
        return "[1 ... 3]"


class FakeScalar:
    """Like a NumPy scalar: item() gives a Python number."""

    def __init__(self, value: float) -> None:
        self.value = value

    def item(self) -> float:
        return self.value


class SelfList:
    """tolist() returns another SelfList, so it never ends in a list."""

    calls = 0

    def tolist(self) -> SelfList:
        SelfList.calls += 1
        return SelfList()

    def __str__(self) -> str:
        return "self list"


class FakeInt:
    """Like numpy.int64: an integer that is not an int, with __index__."""

    def __init__(self, value: int) -> None:
        self.value = value

    def __index__(self) -> int:
        return self.value


class Opaque:
    def __str__(self) -> str:
        return "opaque thing"


class BrokenRepr:
    def __repr__(self) -> str:
        raise RuntimeError("no repr")


class UnreadableMapping(Mapping[str, Any]):
    """A mapping that fails when read, so no conversion can encode it."""

    def __getitem__(self, key: str) -> Any:
        raise KeyError(key)

    def __iter__(self) -> Iterator[str]:
        raise RuntimeError("cannot read this mapping")

    def __len__(self) -> int:
        return 1


def _reject_constant(token: str) -> Any:
    raise ValueError(f"{token} is not JSON")


@pytest.fixture
def bodies(monkeypatch: pytest.MonkeyPatch) -> Iterator[list[dict[str, Any]]]:
    """Send through the SDK's real HTTP client to a mock server, and collect each body.

    A body is parsed the way the Go server parses it: NaN and Infinity are not JSON.
    """
    received: list[dict[str, Any]] = []
    real_client = httpx.Client

    def answer(request: httpx.Request) -> httpx.Response:
        received.append(json.loads(request.content, parse_constant=_reject_constant))
        return httpx.Response(200, json={"status": "ok"})

    def mock_client(**kwargs: Any) -> httpx.Client:
        return real_client(transport=httpx.MockTransport(answer), **kwargs)

    monkeypatch.setattr(httpx, "Client", mock_client)
    Continua._instance = None
    yield received
    Continua._instance = None


def _sent(bodies: list[dict[str, Any]], kind: str) -> list[dict[str, Any]]:
    return [item for body in bodies for item in body.get(kind, [])]


def _send_span_input(value: Any) -> None:
    client = Continua.init(endpoint="http://localhost:8080")
    try:
        client.ingest(
            traces=[{"trace_id": "t1", "name": "trace"}],
            spans=[{"trace_id": "t1", "span_id": "s1", "name": "step", "input": value}],
            flush=True,
        )
    finally:
        client.shutdown()


@pytest.mark.parametrize(
    ("value", "expected"),
    [
        (WHEN, "2026-12-15T10:30:00+00:00"),
        (date(2026, 12, 15), "2026-12-15"),
        (time(10, 30), "10:30:00"),
        ({"b", "a"}, ["a", "b"]),
        (frozenset({2, 1}), [1, 2]),
        (b"hello", "hello"),
        (bytearray(b"abc"), "abc"),
        # The server rejects a whole request with a NUL in any string.
        (b"\x00\x01", "<bytes len=2>"),
        (b"\xff\xfe\xfd", "<bytes len=3>"),
        (Decimal("1.50"), "1.50"),
        (
            uuid.UUID("12345678-1234-5678-1234-567812345678"),
            "12345678-1234-5678-1234-567812345678",
        ),
        (PurePosixPath("/srv/data.csv"), "/srv/data.csv"),
        (Color.RED, "red"),
        (ValueError("bad input"), "ValueError: bad input"),
        (Doc("report", WHEN), {"title": "report", "created": "2026-12-15T10:30:00+00:00"}),
        (Item(name="x", when=WHEN), {"name": "x", "when": "2026-12-15T10:30:00+00:00"}),
        (BrokenModel(name="x"), "name='x'"),
        (FakeArray([1, 2, 3]), [1, 2, 3]),
        (FakeArray([WHEN]), ["2026-12-15T10:30:00+00:00"]),
        (FakeScalar(0.5), 0.5),
        # A Decimal outside the numeric fields keeps its exact text.
        (Decimal("0.0012"), "0.0012"),
        (float("nan"), None),
        (float("inf"), None),
        (float("-inf"), None),
        ({(1, 2): "x"}, {"(1, 2)": "x"}),
        ({float("nan"): "x"}, {"nan": "x"}),
        (Opaque(), "opaque thing"),
        (BrokenRepr(), "<unprintable BrokenRepr>"),
        (
            {"when": WHEN, "tags": {"z"}, "score": float("nan"), "doc": Doc("d", WHEN)},
            {
                "when": "2026-12-15T10:30:00+00:00",
                "tags": ["z"],
                "score": None,
                "doc": {"title": "d", "created": "2026-12-15T10:30:00+00:00"},
            },
        ),
    ],
    ids=lambda value: type(value).__name__,
)
def test_a_value_json_cannot_encode_is_converted_and_sent(
    bodies: list[dict[str, Any]], value: Any, expected: Any
) -> None:
    _send_span_input(value)

    assert _sent(bodies, "traces") == [{"trace_id": "t1", "name": "trace"}]
    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"] == expected


def test_a_set_that_cannot_be_sorted_is_sent_as_a_list(bodies: list[dict[str, Any]]) -> None:
    _send_span_input({1, "a"})

    [sent_span] = _sent(bodies, "spans")
    assert sorted(sent_span["input"], key=str) == [1, "a"]


def test_a_mock_becomes_text_without_converting_what_its_methods_return(
    bodies: list[dict[str, Any]],
) -> None:
    """A mock answers tolist() with another mock, which used to repeat to the recursion limit."""
    mocks = [MagicMock() for _ in range(20)]

    _send_span_input({"one": mocks[0], "many": mocks})

    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"]["one"] == str(mocks[0])
    assert sent_span["input"]["many"] == [str(mock) for mock in mocks]
    for mock in mocks:
        mock.tolist.return_value.tolist.assert_not_called()
        mock.item.return_value.item.assert_not_called()


def test_a_tolist_that_does_not_return_a_list_is_not_used(bodies: list[dict[str, Any]]) -> None:
    SelfList.calls = 0

    _send_span_input(SelfList())

    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"] == "self list"
    assert SelfList.calls == 1


def test_a_circular_reference_is_cut(bodies: list[dict[str, Any]]) -> None:
    loop: dict[str, Any] = {"name": "loop"}
    loop["self"] = loop
    items: list[Any] = [1]
    items.append(items)

    _send_span_input({"dict": loop, "list": items})

    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"] == {
        "dict": {"name": "loop", "self": "<circular reference>"},
        "list": [1, "<circular reference>"],
    }


def test_a_value_used_twice_is_not_taken_for_a_circular_reference(
    bodies: list[dict[str, Any]],
) -> None:
    shared = [1, 2]

    _send_span_input({"a": shared, "b": shared, "when": WHEN})

    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"] == {"a": [1, 2], "b": [1, 2], "when": "2026-12-15T10:30:00+00:00"}


def test_values_that_encode_today_are_sent_unchanged(bodies: list[dict[str, Any]]) -> None:
    value = {"text": "héllo ✓", "n": 3, "x": 1.25, "ok": True, "none": None, "t": (1, [2])}

    _send_span_input(value)

    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"] == {
        "text": "héllo ✓",
        "n": 3,
        "x": 1.25,
        "ok": True,
        "none": None,
        "t": [1, [2]],
    }


def test_the_callers_value_is_not_changed(bodies: list[dict[str, Any]]) -> None:
    value = {"when": WHEN, "tags": {"a"}}

    _send_span_input(value)

    assert value == {"when": WHEN, "tags": {"a"}}


def test_a_bad_value_does_not_drop_the_rest_of_the_batch(
    bodies: list[dict[str, Any]], caplog: pytest.LogCaptureFixture
) -> None:
    """The issue's script: a datetime in one trace used to drop all three traces."""
    client = Continua.init(endpoint="http://localhost:8080")

    @trace(name="good_trace_before")
    def good_before() -> None:
        with span("fine") as s:
            s.set_input({"ok": True})

    @trace(name="bad_trace")
    def bad() -> None:
        with span("step") as s:
            s.set_input({"when": WHEN})

    @trace(name="good_trace_after")
    def good_after() -> None:
        with span("fine") as s:
            s.set_input({"ok": True})

    with caplog.at_level(logging.ERROR, logger="continua"):
        good_before()
        bad()
        good_after()
        client.shutdown()

    assert caplog.records == []
    names = [sent_trace["name"] for sent_trace in _sent(bodies, "traces")]
    assert names == ["good_trace_before"] * 2 + ["bad_trace"] * 2 + ["good_trace_after"] * 2
    # A span's start record goes out before set_input, so only its end record has input.
    inputs = [sent_span.get("input") for sent_span in _sent(bodies, "spans")]
    assert inputs == [None, {"ok": True}, None, {"when": "2026-12-15T10:30:00+00:00"}] + [
        None,
        {"ok": True},
    ]


def test_a_record_that_cannot_be_encoded_is_dropped_alone(
    bodies: list[dict[str, Any]], caplog: pytest.LogCaptureFixture
) -> None:
    client = Continua.init(endpoint="http://localhost:8080")

    with caplog.at_level(logging.ERROR, logger="continua"):
        client.ingest(
            traces=[{"trace_id": "t1", "name": "trace"}],
            spans=[
                {"trace_id": "t1", "span_id": "before", "name": "step"},
                {"trace_id": "t1", "span_id": "bad", "name": "step", "input": UnreadableMapping()},
                {"trace_id": "t1", "span_id": "after", "name": "step"},
            ],
            flush=True,
        )
        client.shutdown()

    assert _sent(bodies, "traces") == [{"trace_id": "t1", "name": "trace"}]
    assert [sent_span["span_id"] for sent_span in _sent(bodies, "spans")] == ["before", "after"]
    [record] = caplog.records
    assert "dropped 1 spans" in record.getMessage()
    assert "cannot read this mapping" in record.getMessage()


def test_a_record_nested_too_deep_is_dropped_alone(
    bodies: list[dict[str, Any]], caplog: pytest.LogCaptureFixture
) -> None:
    deep: list[Any] = []
    inner = deep
    for _ in range(100_000):
        inner.append([])
        inner = inner[0]
    client = Continua.init(endpoint="http://localhost:8080")

    with caplog.at_level(logging.ERROR, logger="continua"):
        client.ingest(
            traces=[{"trace_id": "t1", "name": "trace"}],
            spans=[
                {"trace_id": "t1", "span_id": "before", "name": "step"},
                {"trace_id": "t1", "span_id": "deep", "name": "step", "input": deep},
                {"trace_id": "t1", "span_id": "after", "name": "step"},
            ],
            flush=True,
        )
        client.shutdown()

    assert [sent_span["span_id"] for sent_span in _sent(bodies, "spans")] == ["before", "after"]
    [record] = caplog.records
    assert "dropped 1 spans" in record.getMessage()
    assert "recursion" in record.getMessage()


def test_a_converted_record_over_the_size_limit_is_cut(bodies: list[dict[str, Any]]) -> None:
    _send_span_input({"when": WHEN, "blob": "y" * (5 * 1024 * 1024)})

    [sent_span] = _sent(bodies, "spans")
    # Longer than the server's 64 KiB payload limit, so the server still flags it truncated.
    assert sent_span["input"].startswith('{"when":"2026-12-15T10:30:00+00:00","blob":"yyy')
    assert 64 * 1024 < len(sent_span["input"].encode()) <= 128 * 1024


@pytest.mark.parametrize(
    ("value", "expected"),
    [
        ("a\x00b", "a\ufffdb"),
        ({"k\x00": ["v\x00"]}, {"k\ufffd": ["v\ufffd"]}),
        # The literal text \u0000 holds no NUL, so it arrives unchanged.
        ("C:\\u0000dir", "C:\\u0000dir"),
        ("cut \ud83d", "cut \ufffd"),
        ({"k\udc80": ["\ud83d", "\U0001f600"]}, {"k\ufffd": ["\ufffd", "\U0001f600"]}),
    ],
    ids=["text", "key-and-list", "literal-escape-text", "surrogate", "surrogate-in-key-and-list"],
)
def test_a_character_no_request_can_carry_is_replaced(
    bodies: list[dict[str, Any]], value: Any, expected: Any
) -> None:
    """The server rejects a NUL in any string, and UTF-8 cannot encode a lone surrogate."""
    _send_span_input(value)

    assert _sent(bodies, "traces") == [{"trace_id": "t1", "name": "trace"}]
    [sent_span] = _sent(bodies, "spans")
    assert sent_span["input"] == expected


def test_a_nul_character_in_a_span_name_is_replaced(bodies: list[dict[str, Any]]) -> None:
    client = Continua.init(endpoint="http://localhost:8080")

    with TraceContext(name="trace"):
        with span("step\x00one"):
            pass
    client.shutdown()

    assert [sent_span["name"] for sent_span in _sent(bodies, "spans")] == ["step\ufffdone"] * 2


def test_fields_the_server_types_as_numbers_stay_numbers(bodies: list[dict[str, Any]]) -> None:
    """Text in total_cost, a token count, sequence, or depth fails the whole request."""
    client = Continua.init(endpoint="http://localhost:8080")
    client.ingest(
        traces=[{"trace_id": "t1", "name": "trace"}],
        spans=[
            {
                "trace_id": "t1",
                "span_id": "s1",
                "name": "step",
                "prompt_tokens": FakeInt(5),
                "completion_tokens": Decimal("7"),
                "total_tokens": 12,
                "total_cost": Decimal("0.0012"),
                "sequence": FakeInt(2),
                "depth": FakeInt(1),
            },
            {
                "trace_id": "t1",
                "span_id": "s2",
                "name": "step",
                "prompt_tokens": Decimal("7.5"),
                "completion_tokens": Decimal("Infinity"),
                "total_cost": float("nan"),
            },
        ],
        events=[{"trace_id": "t1", "span_id": "s1", "sequence": FakeInt(3), "payload": {}}],
        flush=True,
    )
    client.shutdown()

    first, second = _sent(bodies, "spans")
    assert first == {
        "trace_id": "t1",
        "span_id": "s1",
        "name": "step",
        "prompt_tokens": 5,
        "completion_tokens": 7,
        "total_tokens": 12,
        "total_cost": 0.0012,
        "sequence": 2,
        "depth": 1,
    }
    integer_fields = ("prompt_tokens", "completion_tokens", "total_tokens", "sequence", "depth")
    assert all(type(first[field]) is int for field in integer_fields)
    # A value that is not a finite number of the field's kind becomes null.
    assert second["prompt_tokens"] is None
    assert second["completion_tokens"] is None
    assert second["total_cost"] is None
    [event] = _sent(bodies, "events")
    assert event["sequence"] == 3


def test_set_cost_with_a_decimal_is_sent_as_a_number(bodies: list[dict[str, Any]]) -> None:
    client = Continua.init(endpoint="http://localhost:8080")

    with TraceContext(name="trace"):
        with span("step") as s:
            s.set_cost(Decimal("0.0012"))
    client.shutdown()

    assert _sent(bodies, "spans")[-1]["total_cost"] == 0.0012


def test_a_decorated_function_can_return_a_dataclass(bodies: list[dict[str, Any]]) -> None:
    client = Continua.init(endpoint="http://localhost:8080")

    @trace(name="returns_dataclass")
    def run() -> Doc:
        return Doc("answer", WHEN)

    result = run()
    client.shutdown()

    assert result == Doc("answer", WHEN), "the caller gets its own return value"
    [_, end] = _sent(bodies, "traces")
    assert end["output"] == {"title": "answer", "created": "2026-12-15T10:30:00+00:00"}


@pytest.mark.parametrize(
    ("error", "expected"),
    [
        ("upstream returned 503", "upstream returned 503"),
        (ValueError("bad input"), "ValueError: bad input"),
        (TimeoutError(), "TimeoutError"),
    ],
)
def test_set_error_takes_a_message_or_an_exception(
    bodies: list[dict[str, Any]], error: str | BaseException, expected: str
) -> None:
    client = Continua.init(endpoint="http://localhost:8080")

    with TraceContext(name="trace"):
        with span("step") as s:
            s.set_error(error)
    client.shutdown()

    assert s.status == "failed"
    assert s.status_message == expected
    end = _sent(bodies, "spans")[-1]
    assert end["status"] == "failed"
    assert end["status_message"] == expected
