"""How every client picks its endpoint, project, and bearer token."""

from __future__ import annotations

from collections.abc import Callable, Iterator
from typing import Any

import httpx
import pytest

from continua import ActivityWorker, Continua, EngineControlClient, resolve_connection

RUN_ID = "8fb17dc9-6565-4f3e-b671-8fd437416534"
ENV_VARS = ("CONTINUA_ENDPOINT", "CONTINUA_PROJECT", "CONTINUA_AUTH_TOKEN")


@pytest.fixture
def sent(monkeypatch: pytest.MonkeyPatch) -> Iterator[list[httpx.Request]]:
    """Answer every request the SDK sends from a mock server, and collect the requests."""
    requests: list[httpx.Request] = []
    real_client = httpx.Client

    def answer(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        # One body that every call below accepts: a claim and a control response.
        return httpx.Response(
            200,
            json={
                "tasks": [],
                "run_id": RUN_ID,
                "instance_key": "instance-1",
                "accepted": True,
                "wake_applied": False,
            },
        )

    def mock_client(**kwargs: Any) -> httpx.Client:
        return real_client(transport=httpx.MockTransport(answer), **kwargs)

    monkeypatch.setattr(httpx, "Client", mock_client)
    for name in ENV_VARS:
        monkeypatch.delenv(name, raising=False)
    Continua._instance = None
    yield requests
    Continua._instance = None


def send_trace(**kwargs: Any) -> None:
    client = Continua.init(**kwargs)
    try:
        client.ingest(traces=[{"trace_id": "t1", "name": "trace"}], flush=True)
    finally:
        client.shutdown()


def send_engine_control(**kwargs: Any) -> None:
    client = EngineControlClient(**kwargs)
    try:
        client.cancel(RUN_ID)
    finally:
        client.close()


def send_worker_claim(**kwargs: Any) -> None:
    worker = ActivityWorker(**kwargs)
    worker.register("greet", lambda payload: payload)
    try:
        worker.poll_once()
    finally:
        worker.close()


CLIENTS: dict[str, Callable[..., None]] = {
    "Continua": send_trace,
    "EngineControlClient": send_engine_control,
    "ActivityWorker": send_worker_claim,
}
each_client = pytest.mark.parametrize("send", CLIENTS.values(), ids=CLIENTS.keys())


def only_request(requests: list[httpx.Request]) -> httpx.Request:
    assert len(requests) == 1
    assert "X-API-Key" not in requests[0].headers
    return requests[0]


@each_client
def test_no_argument_reaches_localhost_with_no_project_or_token(
    sent: list[httpx.Request], send: Callable[..., None]
) -> None:
    send()

    request = only_request(sent)
    assert request.url.host == "localhost"
    assert request.url.port == 8080
    # Without the header the server uses its "default" project.
    assert "X-Continua-Project" not in request.headers
    assert "Authorization" not in request.headers


@each_client
def test_arguments_set_endpoint_project_and_token(
    sent: list[httpx.Request], send: Callable[..., None]
) -> None:
    send(endpoint="http://continua.test:9000/", project="x", token="t")

    request = only_request(sent)
    assert str(request.url).startswith("http://continua.test:9000/v1/")
    assert request.headers["X-Continua-Project"] == "x"
    assert request.headers["Authorization"] == "Bearer t"


@each_client
def test_env_variables_set_endpoint_project_and_token(
    sent: list[httpx.Request], send: Callable[..., None], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("CONTINUA_ENDPOINT", "http://env.test:9001")
    monkeypatch.setenv("CONTINUA_PROJECT", "env-project")
    monkeypatch.setenv("CONTINUA_AUTH_TOKEN", "env-token")

    send()

    request = only_request(sent)
    assert str(request.url).startswith("http://env.test:9001/v1/")
    assert request.headers["X-Continua-Project"] == "env-project"
    assert request.headers["Authorization"] == "Bearer env-token"


@each_client
def test_arguments_win_over_env_variables(
    sent: list[httpx.Request], send: Callable[..., None], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("CONTINUA_ENDPOINT", "http://env.test:9001")
    monkeypatch.setenv("CONTINUA_PROJECT", "env-project")
    monkeypatch.setenv("CONTINUA_AUTH_TOKEN", "env-token")

    send(endpoint="http://arg.test:9002", project="arg-project", token="arg-token")

    request = only_request(sent)
    assert str(request.url).startswith("http://arg.test:9002/v1/")
    assert request.headers["X-Continua-Project"] == "arg-project"
    assert request.headers["Authorization"] == "Bearer arg-token"


@each_client
def test_project_name_is_sent_as_utf8(
    sent: list[httpx.Request], send: Callable[..., None]
) -> None:
    send(project="équipe")

    request = only_request(sent)
    sent_names = [
        value for key, value in request.headers.raw if key.lower() == b"x-continua-project"
    ]
    assert sent_names == ["équipe".encode()]


@pytest.mark.parametrize("make", [Continua, Continua.init], ids=["Continua", "Continua.init"])
def test_positional_api_key_is_rejected(
    sent: list[httpx.Request], make: Callable[..., Any]
) -> None:
    # Before 0.2.0 the first positional argument was the API key.
    with pytest.raises(ValueError, match="api_key argument was removed in 0.2.0"):
        make("pk_x")
    assert sent == []


@each_client
def test_endpoint_without_scheme_is_rejected(
    sent: list[httpx.Request], send: Callable[..., None], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("CONTINUA_ENDPOINT", "localhost:8080")

    with pytest.raises(ValueError, match="'localhost:8080'"):
        send()
    assert sent == []


def test_resolve_connection_returns_what_the_clients_send(monkeypatch: pytest.MonkeyPatch) -> None:
    for name in ENV_VARS:
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("CONTINUA_AUTH_TOKEN", "env-token")

    endpoint, headers = resolve_connection(project="x")

    assert endpoint == "http://localhost:8080"
    assert headers == {"X-Continua-Project": "x", "Authorization": "Bearer env-token"}
