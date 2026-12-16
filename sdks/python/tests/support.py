"""Shared assertions for Python SDK tests."""

from __future__ import annotations

import importlib
import itertools
import re
from datetime import datetime, timedelta, timezone
from typing import Any

import pytest

EVENT_TS_PATTERN = re.compile(
    r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{6}Z"
)
RFC3339_TIMESTAMP_PATTERN = re.compile(
    r"^(?P<head>\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})"
    r"(?:\.(?P<fraction>\d+))?"
    r"(?P<offset>Z|[+-]\d{2}:\d{2})$"
)


def assert_event_metadata(event: dict[str, Any], *, sequence: int) -> None:
    """Assert common explicit-event metadata fields emitted by the SDK."""
    assert event.get("sequence") == sequence
    event_ts = event.get("event_ts")
    assert isinstance(event_ts, str)
    assert EVENT_TS_PATTERN.fullmatch(event_ts) is not None


def parse_rfc3339_timestamp(value: str) -> datetime:
    """Parse RFC 3339 timestamps with either Z or explicit UTC offsets."""
    match = RFC3339_TIMESTAMP_PATTERN.fullmatch(value)
    if match is None:
        raise ValueError(f"Invalid RFC 3339 timestamp: {value}")

    fraction = match.group("fraction")
    normalized_fraction = ""
    if fraction is not None:
        normalized_fraction = f".{fraction[:6].ljust(6, '0')}"

    offset = match.group("offset")
    normalized_offset = "+00:00" if offset == "Z" else offset

    return datetime.fromisoformat(
        f"{match.group('head')}{normalized_fraction}{normalized_offset}"
    )


CLOCK_WALL_START = datetime(2026, 1, 1, 12, 0, tzinfo=timezone.utc)


def install_stepping_back_clock(monkeypatch: pytest.MonkeyPatch, *module_names: str) -> None:
    """Make the wall clock step back one hour on each read in the named SDK modules.

    The monotonic clock in those modules moves forward 0.25 s on each read, as a
    real monotonic clock does when NTP or a VM resume moves the wall clock back.
    """
    wall_reads = itertools.count()
    monotonic_reads = itertools.count()

    class SteppingBackDatetime(datetime):
        @classmethod
        def now(cls, tz: Any = None) -> SteppingBackDatetime:  # type: ignore[override]
            stepped = CLOCK_WALL_START - timedelta(hours=next(wall_reads))
            return cls.fromtimestamp(stepped.timestamp(), tz)

    def monotonic() -> float:
        return 100.0 + 0.25 * next(monotonic_reads)

    for name in module_names:
        module = importlib.import_module(name)
        monkeypatch.setattr(module, "datetime", SteppingBackDatetime)
        monkeypatch.setattr(module, "monotonic", monotonic)
