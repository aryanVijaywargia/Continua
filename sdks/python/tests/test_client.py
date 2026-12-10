"""Tests for the Continua client."""

import json
import logging
from unittest.mock import MagicMock, patch

import httpx
import pytest


def test_ingest_adds_to_batch_queue():
    """Test that ingest adds items to the batch queue."""
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_client_class.return_value = mock_client

        from continua import Continua

        # Reset singleton
        Continua._instance = None

        client = Continua(api_key="test-key", endpoint="http://localhost:8080")

        # Add items via ingest (without flush)
        client.ingest(
            traces=[{"trace_id": "t1", "name": "test"}],
            spans=[{"trace_id": "t1", "span_id": "s1", "name": "span1"}],
        )

        # Verify items were added to batch queue (not sent yet)
        assert len(client._batch._traces) == 1
        assert len(client._batch._spans) == 1

        # Verify no HTTP calls were made yet
        mock_client.post.assert_not_called()

        # Cleanup
        client._batch.shutdown()


def test_ingest_with_flush_sends_immediately():
    """Test that ingest with flush=True sends items immediately."""
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_response = MagicMock()
        mock_response.json.return_value = {"status": "ok", "batch_key": "test"}
        mock_client.post.return_value = mock_response
        mock_client_class.return_value = mock_client

        from continua import Continua

        Continua._instance = None
        client = Continua(api_key="test-key", endpoint="http://localhost:8080")

        # Add items via ingest with flush=True
        client.ingest(
            traces=[{"trace_id": "t1", "name": "test"}],
            spans=[{"trace_id": "t1", "span_id": "s1", "name": "span1"}],
            flush=True,
        )

        # Verify HTTP call was made
        mock_client.post.assert_called_once()
        call_args = mock_client.post.call_args
        assert call_args[0][0] == "/v1/ingest"

        payload = call_args[1]["json"]
        assert len(payload["traces"]) == 1
        assert len(payload["spans"]) == 1
        assert "batch_key" in payload
        assert call_args[1]["params"] is None
        assert call_args[1]["headers"] is None

        # Cleanup
        client._batch.shutdown()


def test_ingest_empty_does_nothing():
    """Test that ingest with no data does nothing."""
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_client_class.return_value = mock_client

        from continua import Continua

        Continua._instance = None
        client = Continua(api_key="test-key", endpoint="http://localhost:8080")

        # Call ingest with no data
        client.ingest()

        # Should not call the server
        mock_client.post.assert_not_called()

        # Batch queue should be empty
        assert len(client._batch._traces) == 0
        assert len(client._batch._spans) == 0

        client._batch.shutdown()


def test_singleton_pattern():
    """Test that init creates a singleton."""
    with patch("continua.client.httpx.Client"):
        from continua import Continua

        Continua._instance = None

        client1 = Continua.init(api_key="key1", endpoint="http://localhost:8080")
        client2 = Continua.get_instance()

        assert client1 is client2

        client1.shutdown()
        Continua._instance = None


def test_get_instance_raises_without_init():
    """Test that get_instance raises if not initialized."""
    from continua import Continua

    Continua._instance = None

    with pytest.raises(RuntimeError, match="not initialized"):
        Continua.get_instance()


def test_sync_ingest_mode_sets_sync_query_param():
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_response = MagicMock()
        mock_response.json.return_value = {"status": "ok", "batch_key": "test"}
        mock_client.post.return_value = mock_response
        mock_client_class.return_value = mock_client

        from continua import Continua

        Continua._instance = None
        client = Continua(
            api_key="test-key",
            endpoint="http://localhost:8080",
            ingest_mode="sync",
        )

        client.ingest(traces=[{"trace_id": "t1", "name": "test"}], flush=True)

        call_args = mock_client.post.call_args
        assert call_args[1]["params"] == {"sync": True}
        assert call_args[1]["headers"] is None
        client._batch.shutdown()


def test_async_v2_ingest_mode_sets_header():
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_response = MagicMock()
        mock_response.json.return_value = {"status": "accepted", "batch_key": "test"}
        mock_client.post.return_value = mock_response
        mock_client_class.return_value = mock_client

        from continua import Continua

        Continua._instance = None
        client = Continua(
            api_key="test-key",
            endpoint="http://localhost:8080",
            ingest_mode="async_v2",
        )

        client.ingest(traces=[{"trace_id": "t1", "name": "test"}], flush=True)

        call_args = mock_client.post.call_args
        assert call_args[1]["params"] is None
        assert call_args[1]["headers"] == {"X-Continua-Async-Version": "2"}
        client._batch.shutdown()


def test_wait_for_batch_returns_terminal_response():
    with patch("continua.client.httpx.Client") as mock_client_class:
        with patch("continua.client.time.sleep"):
            mock_client = MagicMock()
            mock_client.get.side_effect = [
                MagicMock(json=MagicMock(return_value={"status": "accepted"}), status_code=200),
                MagicMock(json=MagicMock(return_value={"status": "processing"}), status_code=200),
                MagicMock(
                    json=MagicMock(return_value={"status": "completed", "batch_id": "b1"}),
                    status_code=200,
                ),
            ]
            mock_client_class.return_value = mock_client

            from continua import Continua

            Continua._instance = None
            client = Continua(api_key="test-key", endpoint="http://localhost:8080")

            result = client.wait_for_batch("batch-1", timeout=5, poll_interval=0.01)

            assert result["status"] == "completed"
            assert mock_client.get.call_count == 3
            client._batch.shutdown()


def test_wait_for_batch_times_out():
    with patch("continua.client.httpx.Client") as mock_client_class:
        with patch("continua.client.time.sleep"):
            with patch("continua.client.time.monotonic", side_effect=[0.0, 0.1, 0.2, 0.3]):
                mock_client = MagicMock()
                mock_client.get.return_value = MagicMock(
                    json=MagicMock(return_value={"status": "processing"}),
                    status_code=200,
                )
                mock_client_class.return_value = mock_client

                from continua import Continua

                Continua._instance = None
                client = Continua(api_key="test-key", endpoint="http://localhost:8080")

                with pytest.raises(TimeoutError, match="Timed out waiting for batch"):
                    client.wait_for_batch("batch-1", timeout=0.15, poll_interval=0.01)

                client._batch.shutdown()


def test_wait_for_batch_not_found_is_clear():
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_response = MagicMock(status_code=404)
        mock_response.text = "not found"
        mock_client.get.return_value = mock_response
        mock_client_class.return_value = mock_client

        from continua import Continua
        from continua.exceptions import NetworkError

        Continua._instance = None
        client = Continua(api_key="test-key", endpoint="http://localhost:8080")

        with pytest.raises(NetworkError, match="Batch not found"):
            client.wait_for_batch("batch-1", timeout=1, poll_interval=0.01)

        client._batch.shutdown()


_SERVER_BODY_LIMIT = 5 * 1024 * 1024  # internal/api/server.go MaxBodySize


def _ingest_response(status_code: int, body: dict | None = None) -> httpx.Response:
    return httpx.Response(
        status_code,
        json=body or {},
        request=httpx.Request("POST", "http://localhost:8080/v1/ingest"),
    )


def _encoded_size(payload: dict) -> int:
    return len(json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode())


@pytest.fixture
def sync_client():
    with patch("continua.client.httpx.Client") as mock_client_class:
        mock_client = MagicMock()
        mock_client_class.return_value = mock_client

        from continua import Continua

        Continua._instance = None
        client = Continua(api_key="test-key", ingest_mode="sync")
        yield client, mock_client
        client._batch.shutdown()


def _sent_items(mock_client: MagicMock, kind: str) -> list[dict]:
    return [
        item
        for call in mock_client.post.call_args_list
        for item in call.kwargs["json"].get(kind, [])
    ]


def test_flush_splits_a_batch_over_the_server_body_limit(sync_client):
    client, mock_client = sync_client
    mock_client.post.return_value = _ingest_response(200)
    big_output = "x" * (2 * 1024 * 1024)
    spans = [
        {"trace_id": "t1", "span_id": f"s{i}", "name": "tool", "output": big_output}
        for i in range(3)
    ]

    client.ingest(traces=[{"trace_id": "t1", "name": "small"}], spans=spans, flush=True)

    payloads = [call.kwargs["json"] for call in mock_client.post.call_args_list]
    assert len(payloads) > 1
    assert all(_encoded_size(payload) < _SERVER_BODY_LIMIT for payload in payloads)
    assert len({payload["batch_key"] for payload in payloads}) == len(payloads)
    # Traces go first so every later request can reference them.
    assert payloads[0]["traces"] == [{"trace_id": "t1", "name": "small"}]
    assert [span["span_id"] for span in _sent_items(mock_client, "spans")] == ["s0", "s1", "s2"]


def test_payload_too_large_response_splits_and_retries(sync_client):
    client, mock_client = sync_client
    accepted: list[str] = []

    def respond(path, **kwargs):
        items = [
            item.get("span_id", item["trace_id"])
            for kind in ("traces", "spans", "events")
            for item in kwargs["json"].get(kind, [])
        ]
        if len(items) > 1:
            return _ingest_response(413, {"error": "batch exceeds 5MB limit"})
        accepted.extend(items)
        return _ingest_response(200)

    mock_client.post.side_effect = respond
    client.ingest(
        traces=[{"trace_id": "t1", "name": "small"}],
        spans=[{"trace_id": "t1", "span_id": f"s{i}", "name": "tool"} for i in range(2)],
        flush=True,
    )

    assert accepted == ["t1", "s0", "s1"]


def test_single_item_over_the_body_limit_is_sent_with_a_cut_payload(sync_client):
    client, mock_client = sync_client
    mock_client.post.return_value = _ingest_response(200)
    huge = {"content": "y" * (6 * 1024 * 1024)}

    client.ingest(
        traces=[{"trace_id": "t1", "name": "small"}],
        spans=[{"trace_id": "t1", "span_id": "big", "name": "tool", "input": "q", "output": huge}],
        flush=True,
    )

    payloads = [call.kwargs["json"] for call in mock_client.post.call_args_list]
    assert all(_encoded_size(payload) < _SERVER_BODY_LIMIT for payload in payloads)
    assert _sent_items(mock_client, "traces") == [{"trace_id": "t1", "name": "small"}]
    [span] = _sent_items(mock_client, "spans")
    assert span["input"] == "q"
    # Longer than the server's 64 KiB payload limit, so the server still flags it truncated.
    assert span["output"].startswith('{"content":"yyy')
    assert 64 * 1024 < len(span["output"].encode()) <= 128 * 1024
    assert huge == {"content": "y" * (6 * 1024 * 1024)}, "the caller's object is not mutated"


def test_single_item_with_oversized_object_fields_keeps_them_objects(sync_client):
    """An event payload or span metadata over the limit used to be sent whole and dropped on 413.

    The server types them as JSON objects, so the cut keeps them objects: a string there
    would fail validation for the whole request.
    """
    client, mock_client = sync_client
    mock_client.post.return_value = _ingest_response(200)
    blob = "z" * (5 * 1024 * 1024)
    many = {f"doc{i}": "d" * (100 * 1024) for i in range(60)}

    client.ingest(
        traces=[{"trace_id": "t1", "name": "small"}],
        spans=[{"trace_id": "t1", "span_id": "s1", "name": "tool", "metadata": {**many, "k": "v"}}],
        events=[
            {
                "trace_id": "t1",
                "span_id": "s1",
                "event_type": "state_change",
                "message": "m" * (5 * 1024 * 1024),
                "payload": {"key": "plan", "blob": blob},
            }
        ],
        flush=True,
    )

    payloads = [call.kwargs["json"] for call in mock_client.post.call_args_list]
    assert all(_encoded_size(payload) < _SERVER_BODY_LIMIT for payload in payloads)
    [event] = _sent_items(mock_client, "events")
    assert event["payload"]["key"] == "plan"
    assert event["payload"]["blob"] == "z" * (128 * 1024)
    # Longer than the server's 64 KiB payload limit, so the server still flags it truncated.
    assert 64 * 1024 < len(json.dumps(event["payload"])) <= 256 * 1024
    assert event["message"] == "m" * (128 * 1024)
    [span] = _sent_items(mock_client, "spans")
    metadata = span["metadata"]
    assert isinstance(metadata, dict)
    assert metadata["doc0"] == many["doc0"], "entries that fit are kept whole"
    assert metadata["k"] == "v", "a small entry after the cut-off still fits"
    assert 64 * 1024 < len(json.dumps(metadata)) <= 256 * 1024


def test_rejected_batch_is_logged_with_what_was_dropped(sync_client, caplog):
    client, mock_client = sync_client
    mock_client.post.return_value = _ingest_response(
        400,
        {"code": "validation_error", "message": "validation failed: unknown trace reference: t9"},
    )

    with caplog.at_level(logging.ERROR, logger="continua"):
        client.ingest(
            spans=[{"trace_id": "t9", "span_id": "s1", "name": "orphan"}],
            events=[{"trace_id": "t9", "span_id": "s1", "event_type": "log"}],
            flush=True,
        )

    [record] = caplog.records
    assert record.levelno == logging.ERROR
    assert "dropped 0 traces, 1 spans, 1 events" in record.getMessage()
    assert "unknown trace reference: t9" in record.getMessage()
