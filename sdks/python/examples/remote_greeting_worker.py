#!/usr/bin/env python3
"""Run the Python activity worker for the remote greeter example.

The worker reads CONTINUA_ENDPOINT, CONTINUA_PROJECT, and CONTINUA_AUTH_TOKEN.
Runbook: /guides/go-workflows-python-activities
"""

from __future__ import annotations

from continua import ActivityWorker


def compose_greeting(input: dict[str, object]) -> dict[str, str]:
    """Compose the greeting returned to the Go workflow."""
    name = input.get("name") or "world"
    return {"greeting": f"hello, {name}"}


def build_worker() -> ActivityWorker:
    """Build a worker registered for the remote greeter activity."""
    worker = ActivityWorker()
    worker.register("examples.compose-greeting", compose_greeting)
    return worker


def main() -> None:
    """Run the blocking worker poll loop."""
    build_worker().run()


if __name__ == "__main__":
    main()
