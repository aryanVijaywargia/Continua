"""A model for the tests: it answers the requests of the Anthropic and OpenAI clients without a
network, and says something else each time.
"""

from __future__ import annotations

import importlib
import json
from collections.abc import Callable
from typing import Any

import anthropic
import openai


def library_of(package: Any) -> Any:
    """Return the module of the HTTP client that the package uses."""
    module = importlib.import_module(f"{package.__name__}._base_client")
    return getattr(module, "httpx2", None) or module.httpx


def sse(events: list[tuple[str | None, Any]]) -> bytes:
    lines = []
    for event, data in events:
        if event is not None:
            lines.append(f"event: {event}\n")
        lines.append(f"data: {data if isinstance(data, str) else json.dumps(data)}\n\n")
    return "".join(lines).encode()


def stream(library: Any, events: list[tuple[str | None, Any]]) -> Any:
    """Return a body that sends one event at a time."""

    class Stream(library.SyncByteStream, library.AsyncByteStream):  # type: ignore[misc]
        def __iter__(self) -> Any:
            return iter([sse([event]) for event in events])

        async def __aiter__(self) -> Any:
            for part in self:
                yield part

    return Stream()


def anthropic_message(content: list[dict[str, Any]], stop: str = "end_turn") -> dict[str, Any]:
    return {
        "id": "msg_1",
        "type": "message",
        "role": "assistant",
        "model": "claude-test",
        "content": content,
        "stop_reason": stop,
        "stop_sequence": None,
        "usage": {"input_tokens": 3, "output_tokens": 5},
    }


def anthropic_events(text: str) -> list[tuple[str | None, Any]]:
    start = {**anthropic_message([]), "stop_reason": None}
    data: list[dict[str, Any]] = [
        {"type": "message_start", "message": start},
        {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}},
        {"type": "ping"},
        *(
            {
                "type": "content_block_delta",
                "index": 0,
                "delta": {"type": "text_delta", "text": part},
            }
            for part in (text[:3], text[3:])
        ),
        {"type": "content_block_stop", "index": 0},
        {
            "type": "message_delta",
            "delta": {"stop_reason": "end_turn", "stop_sequence": None},
            "usage": {"output_tokens": 5},
        },
        {"type": "message_stop"},
    ]
    return [(event["type"], event) for event in data]


def chat(text: str) -> dict[str, Any]:
    message = {"role": "assistant", "content": text}
    return {
        "id": "chatcmpl-1",
        "object": "chat.completion",
        "created": 1,
        "model": "gpt-test",
        "choices": [{"index": 0, "message": message, "finish_reason": "stop"}],
    }


def chat_events(text: str) -> list[tuple[str | None, Any]]:
    def chunk(delta: dict[str, Any], finish: str | None) -> dict[str, Any]:
        choice = {"index": 0, "delta": delta, "finish_reason": finish}
        return {**chat(""), "object": "chat.completion.chunk", "choices": [choice]}

    return [
        (None, chunk({"role": "assistant", "content": text[:3]}, None)),
        (None, chunk({"content": text[3:]}, None)),
        (None, chunk({}, "stop")),
        (None, "[DONE]"),
    ]


def response(text: str) -> dict[str, Any]:
    content = [{"type": "output_text", "text": text, "annotations": []}]
    message = {"type": "message", "id": "m", "role": "assistant", "status": "completed"}
    return {
        "id": "resp_1",
        "object": "response",
        "created_at": 1,
        "model": "gpt-test",
        "status": "completed",
        "error": None,
        "output": [{**message, "content": content}],
        "parallel_tool_calls": True,
        "tool_choice": "auto",
        "tools": [],
    }


def response_events(text: str) -> list[tuple[str | None, Any]]:
    delta = {"type": "response.output_text.delta", "item_id": "m", "output_index": 0}
    delta.update(content_index=0, delta=text, logprobs=[])
    data = [
        {"type": "response.created", "response": {**response(""), "status": "in_progress"}},
        delta,
        {"type": "response.completed", "response": response(text)},
    ]
    return [(event["type"], {**event, "sequence_number": i}) for i, event in enumerate(data)]


class Model:
    """The server. ``requests`` has the bodies that reached it."""

    def __init__(self) -> None:
        self.requests: list[dict[str, Any]] = []
        self.paths: list[str] = []
        # Returns another answer to the request with the number, or None. It can raise.
        self.instead: Callable[[int, Any], Any] = lambda number, library: None

    def __call__(self, request: Any) -> Any:
        library = importlib.import_module(type(request).__module__.partition(".")[0])
        self.requests.append(json.loads(request.content))
        self.paths.append(request.url.path)
        number = len(self.requests)
        instead = self.instead(number, library)
        if instead is not None:
            return instead
        text = f"answer {number}"
        path = request.url.path
        streams = self.requests[-1].get("stream")
        if path.endswith("/chat/completions"):
            found: Any = chat_events(text) if streams else chat(text)
        elif path.endswith("/responses"):
            found = response_events(text) if streams else response(text)
        elif path.endswith("/messages"):
            content = [{"type": "text", "text": text}]
            found = anthropic_events(text) if streams else anthropic_message(content)
        else:
            return library.Response(200, json={"object": "list", "data": [], "model": "m"})
        if not streams:
            return library.Response(200, json=found)
        return library.Response(
            200, headers={"content-type": "text/event-stream"}, stream=stream(library, found)
        )

    def client(self, kind: str, **options: Any) -> Any:
        """Return a client of the type with the name ``kind`` that asks this model."""
        package: Any = openai if "OpenAI" in kind else anthropic
        library = library_of(package)
        http = library.AsyncClient if kind.startswith("Async") else library.Client
        transport = http(transport=library.MockTransport(self))
        return getattr(package, kind)(api_key="k", http_client=transport, **options)
