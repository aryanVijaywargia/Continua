import importlib.util
from contextlib import contextmanager
from pathlib import Path

import pytest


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


def test_main_exits_nonzero_when_verification_fails(monkeypatch):
    demo = load_e2e_demo_module()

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
    monkeypatch.setattr(demo, "verify_demo_data", lambda: False)
    monkeypatch.setattr(demo.time, "sleep", lambda _seconds: None)

    with pytest.raises(SystemExit) as exc:
        demo.main()

    assert exc.value.code == 1
