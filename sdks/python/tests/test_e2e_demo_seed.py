import importlib.util
from contextlib import contextmanager
from pathlib import Path

import httpx
import pytest

DEFAULT_PROJECT_ID = "11111111-1111-4111-8111-111111111111"
TEAM_PROJECT_ID = "22222222-2222-4222-8222-222222222222"
PROJECTS = {
    "projects": [
        {"id": DEFAULT_PROJECT_ID, "name": "default"},
        {"id": TEAM_PROJECT_ID, "name": "team-a"},
    ]
}


def load_e2e_demo_module():
    module_path = Path(__file__).resolve().parents[1] / "examples" / "e2e_demo.py"
    spec = importlib.util.spec_from_file_location("continua_e2e_demo", module_path)
    assert spec is not None
    assert spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_openai_agent_mode_requires_openai_key():
    demo = load_e2e_demo_module()

    demo.AGENT_MODE = "openai"
    demo.OPENAI_API_KEY = ""

    with pytest.raises(RuntimeError, match="OPENAI_API_KEY"):
        demo.require_real_agent_backend()


def test_offline_agent_mode_is_explicit_fallback():
    demo = load_e2e_demo_module()

    demo.AGENT_MODE = "offline"
    result = demo.call_agent_model(
        purpose="unit_test",
        messages=[{"role": "user", "content": "hello"}],
    )

    assert result.provider == "offline"
    assert result.model == "offline-demo-model"
    assert "unit_test" in result.content


def stub_demo_run(monkeypatch, demo, *, verified):
    """Replace the SDK, the agents, and the verification so main() runs offline."""

    class FakeSDKClient:
        def shutdown(self):
            return None

    @contextmanager
    def fake_session(_session_id):
        yield

    monkeypatch.setattr(demo.Continua, "init", lambda **_kwargs: FakeSDKClient())
    monkeypatch.setattr(demo, "session", fake_session)
    monkeypatch.setattr(demo, "run_research_agent", lambda _query: {"ok": True})
    monkeypatch.setattr(demo, "run_code_review_agent", lambda _code: {"ok": True})

    def fake_failing_agent():
        raise TimeoutError("expected failure")

    monkeypatch.setattr(demo, "run_failing_agent", fake_failing_agent)
    monkeypatch.setattr(demo, "verify_demo_data", lambda: verified)
    monkeypatch.setattr(demo.time, "sleep", lambda _seconds: None)


def test_main_exits_nonzero_when_verification_fails(monkeypatch):
    demo = load_e2e_demo_module()
    stub_demo_run(monkeypatch, demo, verified=False)

    with pytest.raises(SystemExit) as exc:
        demo.main()

    assert exc.value.code == 1


def test_console_links_default_to_the_server_the_demo_sends_to(monkeypatch):
    monkeypatch.setenv("CONTINUA_ENDPOINT", "http://127.0.0.1:18480/")
    monkeypatch.delenv("CONTINUA_APP_URL", raising=False)

    assert load_e2e_demo_module().APP_URL == "http://127.0.0.1:18480"

    # CONTINUA_APP_URL points the links at a Vite dev server instead.
    monkeypatch.setenv("CONTINUA_APP_URL", "http://localhost:3000/")

    assert load_e2e_demo_module().APP_URL == "http://localhost:3000"


@pytest.mark.parametrize(
    ("project", "expected"),
    [(None, DEFAULT_PROJECT_ID), ("team-a", TEAM_PROJECT_ID), ("not-listed", None)],
)
def test_find_project_id_picks_the_project_the_sdk_writes_to(monkeypatch, project, expected):
    monkeypatch.delenv("CONTINUA_PROJECT", raising=False)
    if project is not None:
        monkeypatch.setenv("CONTINUA_PROJECT", project)
    demo = load_e2e_demo_module()
    client = httpx.Client(
        transport=httpx.MockTransport(lambda _request: httpx.Response(200, json=PROJECTS))
    )

    assert demo.find_project_id(client) == expected


def refuse_connection(request):
    raise httpx.ConnectError("connection refused", request=request)


@pytest.mark.parametrize(
    "answer",
    [
        lambda _request: httpx.Response(500, json={"error": "internal_error"}),
        lambda _request: httpx.Response(200, text="<html>not json</html>"),
        refuse_connection,
    ],
    ids=["server-error", "not-json", "connection-refused"],
)
def test_find_project_id_returns_none_when_the_lookup_fails(answer):
    demo = load_e2e_demo_module()
    client = httpx.Client(transport=httpx.MockTransport(answer))

    assert demo.find_project_id(client) is None


@pytest.mark.parametrize(
    ("project_id", "query"),
    [(DEFAULT_PROJECT_ID, f"?project_id={DEFAULT_PROJECT_ID}"), (None, "")],
)
def test_main_prints_console_links_in_the_demo_project(monkeypatch, capsys, project_id, query):
    monkeypatch.setenv("CONTINUA_ENDPOINT", "http://127.0.0.1:18480")
    monkeypatch.delenv("CONTINUA_APP_URL", raising=False)
    demo = load_e2e_demo_module()
    stub_demo_run(monkeypatch, demo, verified=True)
    monkeypatch.setattr(demo, "find_project_id", lambda _client: project_id)

    demo.main()

    output = capsys.readouterr().out
    assert f"Open http://127.0.0.1:18480/traces{query} in your browser" in output
    assert f"Open http://127.0.0.1:18480/sessions{query} " in output
    assert "localhost:3000" not in output
