"""The server URL and request headers that every Continua client uses."""

from __future__ import annotations

import os

import httpx

DEFAULT_ENDPOINT = "http://localhost:8080"


def resolve_connection(
    endpoint: str | None = None,
    project: str | None = None,
    token: str | None = None,
) -> tuple[str, httpx.Headers]:
    """Return the server URL and the headers to send with every request.

    ``Continua``, ``EngineControlClient``, and ``ActivityWorker`` use this. Call it to
    send your own REST requests to the same server and project.

    Each argument wins over its environment variable: CONTINUA_ENDPOINT,
    CONTINUA_PROJECT, CONTINUA_AUTH_TOKEN. With no project, the server writes to
    its ``default`` project. With no token, no Authorization header is sent; a
    server on a loopback address needs none.

    Raises:
        ValueError: If the endpoint is not an http:// or https:// URL.
    """
    endpoint = endpoint or os.environ.get("CONTINUA_ENDPOINT") or DEFAULT_ENDPOINT
    if not endpoint.lower().startswith(("http://", "https://")):
        # Before 0.2.0 the first positional argument of Continua was the API key.
        raise ValueError(
            f"endpoint must be an http:// or https:// URL, got {endpoint!r}. "
            "The api_key argument was removed in 0.2.0: the server needs no API key."
        )
    project = project or os.environ.get("CONTINUA_PROJECT")
    token = token or os.environ.get("CONTINUA_AUTH_TOKEN")

    headers: dict[str, str] = {}
    if project:
        headers["X-Continua-Project"] = project
    if token:
        headers["Authorization"] = f"Bearer {token}"
    # A project name may hold any UTF-8 text; httpx encodes header values as ASCII by default.
    return endpoint.rstrip("/"), httpx.Headers(headers, encoding="utf-8")
