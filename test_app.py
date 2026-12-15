import json

import httpx
import pytest
from fastapi.testclient import TestClient

import app as gateway


def _frames():
    return [
        {"type": "agent_start"},
        {"type": "turn_start"},
        {
            "type": "message_update",
            "usage": {"input": 0, "output": 0, "cacheRead": 0, "totalTokens": 0},
            "assistantMessageEvent": {"type": "text_start", "contentIndex": 0},
        },
        {
            "type": "message_update",
            "usage": {"input": 18, "output": 1, "cacheRead": 100, "totalTokens": 119},
            "assistantMessageEvent": {
                "type": "text_delta",
                "contentIndex": 0,
                "delta": "O",
            },
        },
        {
            "type": "message_update",
            "usage": {"input": 18, "output": 2, "cacheRead": 100, "totalTokens": 120},
            "assistantMessageEvent": {
                "type": "text_delta",
                "contentIndex": 0,
                "delta": "K",
            },
        },
        {
            "type": "message_update",
            "usage": {
                "input": 18,
                "output": 2,
                "cacheRead": 100,
                "cacheWrite": 0,
                "totalTokens": 120,
            },
            "assistantMessageEvent": {"type": "text_end", "content": "OK"},
        },
        {
            "type": "turn_end",
            "message": {"role": "assistant", "stopReason": "stop"},
        },
        {"type": "agent_end"},
        {
            "type": "__done",
            "usage": {
                "tokens": {
                    "input": 18,
                    "output": 2,
                    "cacheRead": 100,
                    "cacheWrite": 0,
                    "totalTokens": 120,
                }
            },
        },
    ]


def _sse_body():
    return "".join(
        f"data: {json.dumps(frame, ensure_ascii=False)}\n\n" for frame in _frames()
    )


def _set_env(monkeypatch):
    monkeypatch.setenv("WENDAO_AUTHORIZATION", "test-cookie-value")
    monkeypatch.setenv("WENDAO_WORKSPACE_ID", "workspace-test")
    monkeypatch.setenv("WENDAO_MODEL_ID", "model-test")
    monkeypatch.setenv("WENDAO_PUBLIC_MODEL", "wendao-test")
    monkeypatch.setenv("GATEWAY_API_KEY", "gateway-secret")
    monkeypatch.delenv("WENDAO_COOKIE", raising=False)
    monkeypatch.delenv("WENDAO_AUTHORIZATION_FILE", raising=False)


def test_flatten_single_user_message_is_unchanged():
    assert gateway.flatten_messages([{"role": "user", "content": "hello"}]) == "hello"


def test_flatten_multi_turn_and_content_parts():
    prompt = gateway.flatten_messages(
        [
            {"role": "system", "content": "Be concise."},
            {
                "role": "user",
                "content": [
                    {"type": "text", "text": "First question"},
                    {"type": "input_text", "text": "More context"},
                ],
            },
            {"role": "assistant", "content": "First answer"},
            {"role": "user", "content": "Follow-up"},
        ]
    )
    assert "System:\nBe concise." in prompt
    assert "User:\nFirst question\nMore context" in prompt
    assert "Assistant:\nFirst answer" in prompt
    assert prompt.endswith("User:\nFollow-up")


def test_rejects_image_input():
    with pytest.raises(ValueError, match="image input"):
        gateway.flatten_messages(
            [
                {
                    "role": "user",
                    "content": [
                        {"type": "text", "text": "describe"},
                        {"type": "image_url", "image_url": {"url": "data:image/png;base64,x"}},
                    ],
                }
            ]
        )


def test_streaming_maps_deltas_usage_and_fresh_payload(monkeypatch):
    _set_env(monkeypatch)
    seen = []

    def handler(request: httpx.Request) -> httpx.Response:
        seen.append(request)
        return httpx.Response(
            200,
            headers={"content-type": "text/event-stream; charset=utf-8"},
            content=_sse_body().encode(),
        )

    monkeypatch.setattr(gateway, "UPSTREAM_TRANSPORT", httpx.MockTransport(handler))
    with TestClient(gateway.app) as client:
        with client.stream(
            "POST",
            "/v1/chat/completions",
            headers={"Authorization": "Bearer gateway-secret"},
            json={
                "model": "wendao-test",
                "messages": [{"role": "user", "content": "test"}],
                "stream": True,
                "stream_options": {"include_usage": True},
            },
        ) as response:
            assert response.status_code == 200
            response.read()
            lines = [
                line[6:]
                for line in response.text.splitlines()
                if line.startswith("data: ")
            ]

    assert lines[-1] == "[DONE]"
    chunks = [json.loads(line) for line in lines[:-1]]
    assert chunks[0]["choices"][0]["delta"] == {"role": "assistant", "content": ""}
    assert "".join(
        chunk["choices"][0].get("delta", {}).get("content", "")
        for chunk in chunks
        if chunk["choices"]
    ) == "OK"
    assert chunks[-2]["choices"][0]["finish_reason"] == "stop"
    assert chunks[-1]["choices"] == []
    assert chunks[-1]["usage"] == {
        "prompt_tokens": 118,
        "completion_tokens": 2,
        "total_tokens": 120,
    }

    assert len(seen) == 1
    request = seen[0]
    assert request.method == "POST"
    assert str(request.url) == gateway.UPSTREAM_URL
    assert request.headers["cookie"] == "Authorization=test-cookie-value"
    assert request.headers["login_type"] == "front"
    payload = json.loads(request.content)
    assert payload | {"session_id": "<id>", "turn_id": "<id>"} == {
        "message": "test",
        "enable_critique": False,
        "session_id": "<id>",
        "turn_id": "<id>",
        "workspace_id": "workspace-test",
        "model_id": "model-test",
    }
    assert payload["session_id"] != payload["turn_id"]


def test_non_streaming_returns_openai_completion(monkeypatch):
    _set_env(monkeypatch)

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            headers={"content-type": "text/event-stream; charset=utf-8"},
            content=_sse_body().encode(),
        )

    monkeypatch.setattr(gateway, "UPSTREAM_TRANSPORT", httpx.MockTransport(handler))
    with TestClient(gateway.app) as client:
        response = client.post(
            "/chat/completions",
            headers={"Authorization": "Bearer gateway-secret"},
            json={
                "model": "wendao-test",
                "messages": [{"role": "user", "content": "test"}],
            },
        )

    assert response.status_code == 200
    body = response.json()
    assert body["object"] == "chat.completion"
    assert body["choices"][0]["message"] == {"role": "assistant", "content": "OK"}
    assert body["choices"][0]["finish_reason"] == "stop"
    assert body["usage"]["total_tokens"] == 120


def test_gateway_key_and_expired_upstream_cookie(monkeypatch):
    _set_env(monkeypatch)

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(401, json={"message": "login expired"})

    monkeypatch.setattr(gateway, "UPSTREAM_TRANSPORT", httpx.MockTransport(handler))
    with TestClient(gateway.app) as client:
        unauthorized = client.post(
            "/v1/chat/completions",
            json={"messages": [{"role": "user", "content": "test"}]},
        )
        expired = client.post(
            "/v1/chat/completions",
            headers={"Authorization": "Bearer gateway-secret"},
            json={"messages": [{"role": "user", "content": "test"}]},
        )

    assert unauthorized.status_code == 401
    assert expired.status_code == 502
    assert expired.json()["error"]["code"] == "upstream_auth_failed"
    assert "refresh the cookie" in expired.json()["error"]["message"]


def test_http_200_json_error_is_not_treated_as_success(monkeypatch):
    _set_env(monkeypatch)

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            headers={"content-type": "application/json"},
            json={"code": 500, "message": "unsatisfied Accept header"},
        )

    monkeypatch.setattr(gateway, "UPSTREAM_TRANSPORT", httpx.MockTransport(handler))
    with TestClient(gateway.app) as client:
        response = client.post(
            "/v1/chat/completions",
            headers={"Authorization": "Bearer gateway-secret"},
            json={"messages": [{"role": "user", "content": "test"}]},
        )

    assert response.status_code == 502
    assert response.json()["error"]["code"] == "upstream_not_sse"
    assert "unsatisfied Accept header" in response.json()["error"]["message"]


def test_login_page_hides_qr_placeholder_after_success():
    assert ".qr-wrap.collapsed" in gateway.AUTH_PAGE_HTML
    assert 'id="successMark"' in gateway.AUTH_PAGE_HTML
    assert "qrWrap.classList.toggle('collapsed', !!data.ok)" in gateway.AUTH_PAGE_HTML
