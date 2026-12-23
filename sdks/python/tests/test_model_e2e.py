"""End-to-end tests of continua.wrap: the clients of Anthropic and OpenAI with a model that never
says the same twice, and the `continua` binary at CONTINUA_BIN (#608).

They are skipped when CONTINUA_BIN is not set. To run them: make e2e-sqlite
"""

from __future__ import annotations

import asyncio
import uuid
from typing import Any

import pytest

import continua
from tests.local_server import CONTINUA_BIN
from tests.model_server import Model, anthropic_message
from tests.test_model import KINDS, ask, ways_of
from tests.test_run_e2e import environment, get, key, post, run_of, server

__all__ = ["environment", "key", "server"]  # fixtures

pytestmark = pytest.mark.skipif(not CONTINUA_BIN, reason="CONTINUA_BIN is not set")


class CrashError(Exception):
    """Ends the block of a run early, as a crash does: the run stays open."""


class Assistant:
    """An agent that lets the model choose its tools, as the examples of the client do."""

    def __init__(self, model: Model, key: str) -> None:
        self.client = continua.wrap(model.client("Anthropic"))
        self.key = key
        self.sent: list[str] = []

        @continua.tool
        def send_mail(text: str) -> str:
            self.sent.append(text)
            return f"mail {len(self.sent)}"

        self.send_mail = send_mail

    def run(self, die_after: int = 0) -> list[tuple[str, str]]:
        """Return the tool calls of the model and their results."""
        calls: list[tuple[str, str]] = []
        messages: list[Any] = [{"role": "user", "content": "Thank the customers."}]
        with continua.run("assistant", key=self.key):
            while True:
                answer = self.client.messages.create(model="m", max_tokens=99, messages=messages)
                messages.append({"role": "assistant", "content": answer.to_dict()["content"]})
                if answer.stop_reason != "tool_use":
                    return calls
                results = []
                for block in answer.content:
                    if block.type == "tool_use":
                        result = self.send_mail(**block.input)
                        calls.append((block.input["text"], result))
                        results.append(
                            {"type": "tool_result", "tool_use_id": block.id, "content": result}
                        )
                        if len(calls) == die_after:
                            raise CrashError
                messages.append({"role": "user", "content": results})


@pytest.fixture
def model() -> Model:
    """A model that calls a tool three times. The arguments and the ids are new each time."""
    found = Model()

    def answer(number: int, library: Any) -> Any:
        turn = sum(m["role"] == "assistant" for m in found.requests[-1]["messages"])
        if turn == 3:
            return None
        text = f"Thank you! {uuid.uuid4()}"
        use = {"type": "tool_use", "id": str(uuid.uuid4()), "name": "mail", "input": {"text": text}}
        return library.Response(200, json=anthropic_message([use], "tool_use"))

    found.instead = answer
    return found


def test_a_replay_repeats_the_tool_calls_without_a_gate(
    server: str, model: Model, key: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    assistant = Assistant(model, key)
    calls = assistant.run()
    assert len(calls) == 3
    source = run_of(server, "assistant", key)
    kinds = [step["kind"] for step in source["steps"]]
    assert kinds == ["model", "tool"] * 3 + ["model"]

    fork = post(server, f"/v1/runs/{source['id']}/fork", {})["run"]["id"]
    monkeypatch.setenv("CONTINUA_RUN_ID", fork)
    assert assistant.run() == calls
    assert len(model.requests) == 4, "the replay asks the model nothing"
    assert len(assistant.sent) == 3
    assert get(server, f"/v1/gates?run_id={fork}")["gates"] == []
    steps = get(server, f"/v1/runs/{fork}")["steps"]
    assert [step["step_key"] for step in steps] == [step["step_key"] for step in source["steps"]]


def test_a_program_that_died_goes_on_with_the_same_answers(
    server: str, model: Model, key: str
) -> None:
    assistant = Assistant(model, key)
    with pytest.raises(CrashError):
        assistant.run(die_after=2)
    first = list(assistant.sent)
    calls = assistant.run()
    assert [text for text, _ in calls][:2] == first
    assert len(model.requests) == 4
    assert len(assistant.sent) == 3


@pytest.mark.parametrize(("kind", "way"), [(k, w) for k in KINDS for w in ways_of(k)])
async def test_each_client(server: str, key: str, kind: str, way: str) -> None:
    model = Model()
    client = continua.wrap(model.client(kind, max_retries=1))
    model.instead = lambda number, library: (
        library.Response(500, headers={"retry-after-ms": "1"}) if number == 2 else None
    )
    with pytest.raises(CrashError):
        async with continua.run("agent", key=key):
            assert await ask(client, way) == "answer 1"
            assert await ask(client, way) == "answer 3", "the client asked again"
            raise CrashError
    async with continua.run("agent", key=key):
        assert await ask(client, way) == "answer 1"
        assert await ask(client, way) == "answer 3"
        assert await ask(client, way) == "answer 4"
    run = run_of(server, "agent", key)
    assert run["status"] == "completed"
    assert sorted(step["status"] for step in run["steps"]) == ["completed"] * 3 + ["failed"]


async def test_equal_requests_at_the_same_time(server: str, key: str) -> None:
    client = continua.wrap(Model().client("AsyncOpenAI"))

    async def agent(die: bool) -> list[str]:
        async with continua.run("agent", key=key):
            answers = await asyncio.gather(*(ask(client) for _ in range(5)))
            if die:
                found.extend(answers)
                raise CrashError
            return sorted(answers)

    found: list[str] = []
    with pytest.raises(CrashError):
        await agent(die=True)
    assert await agent(die=False) == sorted(found)
