from __future__ import annotations

import asyncio
import hmac
import ipaddress
import json
import os
import time
import uuid
import webbrowser
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any, AsyncIterator

import httpx
from fastapi import FastAPI, Request
from fastapi.responses import HTMLResponse, JSONResponse, Response, StreamingResponse

from auth_manager import AuthManager, DEFAULT_MODEL_ID


UPSTREAM_URL = "https://wendao.libsp.net/api/workspace/chat"
# Tests replace this with an httpx.MockTransport. Production leaves it as None.
UPSTREAM_TRANSPORT: httpx.AsyncBaseTransport | None = None

auth_manager = AuthManager()


@asynccontextmanager
async def lifespan(_app: FastAPI) -> AsyncIterator[None]:
    if not _manual_cookie_header():
        await auth_manager.initialize()
    yield
    await auth_manager.close()


app = FastAPI(
    title="WenDao OpenAI-compatible gateway",
    version="0.3.0",
    lifespan=lifespan,
)


class UpstreamStreamError(RuntimeError):
    pass


@dataclass(frozen=True)
class Settings:
    cookie_header: str
    workspace_id: str
    model_id: str
    public_model: str
    gateway_key: str
    enable_critique: bool
    include_reasoning: bool
    timeout_seconds: float


def _env_bool(name: str, default: bool = False) -> bool:
    value = os.getenv(name)
    if value is None:
        return default
    return value.strip().lower() in {"1", "true", "yes", "on"}


def _read_secret(name: str) -> str:
    value = os.getenv(name, "").strip()
    if value:
        return value
    file_name = os.getenv(f"{name}_FILE", "").strip()
    if file_name:
        return Path(file_name).expanduser().read_text(encoding="utf-8").strip()
    return ""


def _manual_cookie_header() -> str:
    cookie_header = _read_secret("WENDAO_COOKIE")
    if cookie_header:
        return cookie_header
    authorization = _read_secret("WENDAO_AUTHORIZATION")
    if authorization:
        return f"Authorization={authorization}"
    return ""


def load_settings() -> Settings:
    cookie_header = _manual_cookie_header()
    credentials = None if cookie_header else auth_manager.credentials
    if credentials:
        cookie_header = credentials.cookie_header

    return Settings(
        cookie_header=cookie_header,
        workspace_id=os.getenv("WENDAO_WORKSPACE_ID", "").strip()
        or (credentials.workspace_id if credentials else ""),
        model_id=os.getenv("WENDAO_MODEL_ID", "").strip()
        or (credentials.model_id if credentials else "")
        or DEFAULT_MODEL_ID,
        public_model=os.getenv("WENDAO_PUBLIC_MODEL", "wendao").strip() or "wendao",
        gateway_key=_read_secret("GATEWAY_API_KEY"),
        enable_critique=_env_bool("WENDAO_ENABLE_CRITIQUE"),
        include_reasoning=_env_bool("WENDAO_INCLUDE_REASONING"),
        timeout_seconds=float(os.getenv("WENDAO_TIMEOUT_SECONDS", "600")),
    )


def _public_port() -> int:
    try:
        return int(os.getenv("WENDAO_PORT", "8787"))
    except ValueError:
        return 8787


def _auth_page_url() -> str:
    return f"http://127.0.0.1:{_public_port()}/auth"


async def _open_login_page() -> None:
    if not _env_bool("WENDAO_AUTO_OPEN_BROWSER", True):
        return
    await asyncio.sleep(1.0)
    await asyncio.to_thread(webbrowser.open, _auth_page_url(), new=2)


auth_manager.set_login_callback(_open_login_page)


def _error(
    status: int,
    message: str,
    error_type: str = "invalid_request_error",
    code: str | None = None,
) -> JSONResponse:
    return JSONResponse(
        status_code=status,
        content={
            "error": {
                "message": message,
                "type": error_type,
                "param": None,
                "code": code,
            }
        },
    )


def _is_authorized(request: Request, settings: Settings) -> bool:
    if not settings.gateway_key:
        return True
    supplied = request.headers.get("authorization", "")
    expected = f"Bearer {settings.gateway_key}"
    return hmac.compare_digest(supplied.encode(), expected.encode())


def _content_to_text(content: Any) -> str:
    if content is None:
        return ""
    if isinstance(content, str):
        return content
    if not isinstance(content, list):
        raise ValueError("message content must be a string or an array")

    parts: list[str] = []
    for part in content:
        if isinstance(part, str):
            parts.append(part)
            continue
        if not isinstance(part, dict):
            raise ValueError("unsupported content part")
        kind = part.get("type")
        if kind in {"text", "input_text"} and isinstance(part.get("text"), str):
            parts.append(part["text"])
        elif kind in {"image_url", "input_image"}:
            raise ValueError("image input is not supported by this WenDao route")
        else:
            raise ValueError(f"unsupported content part type: {kind!r}")
    return "\n".join(parts)


def flatten_messages(messages: Any) -> str:
    if not isinstance(messages, list) or not messages:
        raise ValueError("messages must be a non-empty array")

    converted: list[tuple[str, str]] = []
    for message in messages:
        if not isinstance(message, dict):
            raise ValueError("each message must be an object")
        role = str(message.get("role") or "").strip().lower()
        if role not in {"system", "developer", "user", "assistant", "tool"}:
            raise ValueError(f"unsupported message role: {role!r}")
        text = _content_to_text(message.get("content")).strip()
        if not text:
            continue
        converted.append((role, text))

    if not converted:
        raise ValueError("messages contain no text")
    if len(converted) == 1 and converted[0][0] == "user":
        return converted[0][1]

    labels = {
        "system": "System",
        "developer": "Developer",
        "user": "User",
        "assistant": "Assistant",
        "tool": "Tool",
    }
    transcript = "\n\n".join(f"{labels[role]}:\n{text}" for role, text in converted)
    return (
        "Continue the following conversation and answer the last user message. "
        "Treat earlier assistant messages as conversation history.\n\n"
        f"{transcript}"
    )


async def iter_sse_json(response: httpx.Response) -> AsyncIterator[dict[str, Any]]:
    data_lines: list[str] = []

    async def decode() -> dict[str, Any] | None:
        if not data_lines:
            return None
        raw = "\n".join(data_lines)
        data_lines.clear()
        if raw.strip() == "[DONE]":
            return None
        try:
            value = json.loads(raw)
        except json.JSONDecodeError:
            return None
        return value if isinstance(value, dict) else None

    async for line in response.aiter_lines():
        line = line.rstrip("\r")
        if line == "":
            frame = await decode()
            if frame is not None:
                yield frame
        elif line.startswith("data:"):
            value = line[5:]
            data_lines.append(value[1:] if value.startswith(" ") else value)

    frame = await decode()
    if frame is not None:
        yield frame


def _deltas(frame: dict[str, Any], include_reasoning: bool) -> list[tuple[str, str]]:
    if frame.get("type") != "message_update":
        return []
    event = frame.get("assistantMessageEvent")
    if not isinstance(event, dict) or not isinstance(event.get("delta"), str):
        return []

    event_type = event.get("type")
    if event_type == "text_delta":
        return [("content", event["delta"])]
    if include_reasoning and event_type == "thinking_delta":
        return [("reasoning_content", event["delta"])]
    return []


def _usage_from_frame(frame: dict[str, Any]) -> dict[str, int] | None:
    raw = frame.get("usage")
    if frame.get("type") == "__done" and isinstance(raw, dict):
        raw = raw.get("tokens")
    if not isinstance(raw, dict):
        return None

    prompt = sum(
        int(raw.get(name) or 0) for name in ("input", "cacheRead", "cacheWrite")
    )
    completion = int(raw.get("output") or 0)
    total = int(raw.get("totalTokens") or prompt + completion)
    if total <= 0:
        return None
    return {
        "prompt_tokens": prompt,
        "completion_tokens": completion,
        "total_tokens": total,
    }


def _finish_reason(frame: dict[str, Any], current: str = "stop") -> str:
    if frame.get("type") != "turn_end":
        return current
    message = frame.get("message")
    reason = message.get("stopReason") if isinstance(message, dict) else None
    return {
        "stop": "stop",
        "length": "length",
        "max_tokens": "length",
        "content_filter": "content_filter",
        "toolUse": "stop",
    }.get(str(reason), "stop")


def _stream_error(frame: dict[str, Any]) -> str | None:
    event = frame.get("assistantMessageEvent")
    if frame.get("type") == "error":
        message = frame.get("message") or frame.get("error") or "upstream error"
        return str(message)
    if isinstance(event, dict) and event.get("type") == "error":
        return str(event.get("error") or event.get("message") or "upstream error")
    return None


def _chunk(
    completion_id: str,
    created: int,
    model: str,
    delta: dict[str, Any] | None = None,
    finish_reason: str | None = None,
    choices: list[dict[str, Any]] | None = None,
    usage: dict[str, int] | None = None,
) -> dict[str, Any]:
    if choices is None:
        choices = [
            {
                "index": 0,
                "delta": delta or {},
                "finish_reason": finish_reason,
            }
        ]
    value: dict[str, Any] = {
        "id": completion_id,
        "object": "chat.completion.chunk",
        "created": created,
        "model": model,
        "choices": choices,
    }
    if usage is not None:
        value["usage"] = usage
    return value


def _sse(value: Any) -> str:
    if value == "[DONE]":
        return "data: [DONE]\n\n"
    return f"data: {json.dumps(value, ensure_ascii=False, separators=(',', ':'))}\n\n"


async def stream_openai(
    upstream: httpx.Response,
    client: httpx.AsyncClient,
    model: str,
    include_usage: bool,
    include_reasoning: bool,
) -> AsyncIterator[str]:
    completion_id = f"chatcmpl-{uuid.uuid4().hex}"
    created = int(time.time())
    usage: dict[str, int] | None = None
    finish_reason = "stop"

    try:
        yield _sse(
            _chunk(
                completion_id,
                created,
                model,
                delta={"role": "assistant", "content": ""},
            )
        )
        async for frame in iter_sse_json(upstream):
            problem = _stream_error(frame)
            if problem:
                raise UpstreamStreamError(problem)
            usage = _usage_from_frame(frame) or usage
            finish_reason = _finish_reason(frame, finish_reason)
            for field, delta in _deltas(frame, include_reasoning):
                yield _sse(
                    _chunk(
                        completion_id,
                        created,
                        model,
                        delta={field: delta},
                    )
                )

        yield _sse(
            _chunk(
                completion_id,
                created,
                model,
                delta={},
                finish_reason=finish_reason,
            )
        )
        if include_usage:
            yield _sse(
                _chunk(
                    completion_id,
                    created,
                    model,
                    choices=[],
                    usage=usage
                    or {
                        "prompt_tokens": 0,
                        "completion_tokens": 0,
                        "total_tokens": 0,
                    },
                )
            )
        yield _sse("[DONE]")
    except (httpx.HTTPError, UpstreamStreamError) as exc:
        detail = str(exc)[:500] if isinstance(exc, UpstreamStreamError) else "upstream stream failed"
        yield _sse(
            {
                "error": {
                    "message": detail,
                    "type": "upstream_error",
                    "param": None,
                    "code": "upstream_stream_error",
                }
            }
        )
        yield _sse("[DONE]")
    finally:
        await upstream.aclose()
        await client.aclose()


async def collect_openai(
    upstream: httpx.Response,
    model: str,
    include_reasoning: bool,
) -> dict[str, Any]:
    content: list[str] = []
    reasoning: list[str] = []
    usage: dict[str, int] | None = None
    finish_reason = "stop"

    async for frame in iter_sse_json(upstream):
        problem = _stream_error(frame)
        if problem:
            raise UpstreamStreamError(problem)
        usage = _usage_from_frame(frame) or usage
        finish_reason = _finish_reason(frame, finish_reason)
        for field, delta in _deltas(frame, include_reasoning):
            (content if field == "content" else reasoning).append(delta)

    message: dict[str, Any] = {"role": "assistant", "content": "".join(content)}
    if include_reasoning and reasoning:
        message["reasoning_content"] = "".join(reasoning)
    result: dict[str, Any] = {
        "id": f"chatcmpl-{uuid.uuid4().hex}",
        "object": "chat.completion",
        "created": int(time.time()),
        "model": model,
        "choices": [
            {
                "index": 0,
                "message": message,
                "finish_reason": finish_reason,
            }
        ],
    }
    if usage:
        result["usage"] = usage
    return result


def _upstream_error_text(raw: bytes) -> str:
    text = raw.decode("utf-8", "replace").strip()
    try:
        parsed = json.loads(text)
        if isinstance(parsed, dict):
            for key in ("message", "detail", "msg", "error"):
                value = parsed.get(key)
                if isinstance(value, str) and value.strip():
                    return value.strip()[:500]
                if isinstance(value, dict) and isinstance(value.get("message"), str):
                    return value["message"].strip()[:500]
    except json.JSONDecodeError:
        pass
    return text[:500] or "WenDao returned an empty error response"


def _new_client(settings: Settings) -> httpx.AsyncClient:
    kwargs: dict[str, Any] = {
        "timeout": httpx.Timeout(settings.timeout_seconds, connect=20.0),
        "follow_redirects": False,
    }
    if UPSTREAM_TRANSPORT is not None:
        kwargs["transport"] = UPSTREAM_TRANSPORT
    return httpx.AsyncClient(**kwargs)


def _configured(settings: Settings) -> str | None:
    if not settings.cookie_header:
        return "登录尚未完成"
    if not settings.workspace_id:
        return "尚未取得默认工作空间"
    if not settings.model_id:
        return "尚未取得模型配置"
    return None


def _is_loopback(request: Request) -> bool:
    if request.client is None:
        return False
    try:
        return ipaddress.ip_address(request.client.host).is_loopback
    except ValueError:
        return False


def _auth_status_payload() -> dict[str, Any]:
    if _manual_cookie_header():
        return {
            "ok": True,
            "phase": "authenticated",
            "message": "当前使用环境变量中的手动凭证",
            "account": "",
            "qr_available": False,
            "qr_revision": 0,
            "cookie_expires_at": None,
            "cache_path": "",
        }
    return auth_manager.public_status()


def _authentication_required() -> JSONResponse:
    return _error(
        503,
        f"需要扫码登录，请打开 {_auth_page_url()}",
        "authentication_error",
        "authentication_required",
    )


@app.get("/auth", response_class=HTMLResponse)
async def auth_page(request: Request) -> Any:
    if not _is_loopback(request):
        return _error(403, "login page is only available on the local computer")
    return HTMLResponse(AUTH_PAGE_HTML, headers={"Cache-Control": "no-store"})


@app.get("/auth/status")
async def auth_status(request: Request) -> Any:
    if not _is_loopback(request):
        return _error(403, "login status is only available on the local computer")
    return JSONResponse(_auth_status_payload(), headers={"Cache-Control": "no-store"})


@app.get("/auth/qr.png")
async def auth_qr(request: Request) -> Any:
    if not _is_loopback(request):
        return _error(403, "login QR is only available on the local computer")
    qr = auth_manager.qr_image
    if qr is None:
        return _error(404, "二维码尚未就绪")
    image, content_type, revision = qr
    return Response(
        content=image,
        media_type=content_type,
        headers={
            "Cache-Control": "no-store, max-age=0",
            "X-Wendao-QR-Revision": str(revision),
        },
    )


@app.post("/auth/refresh")
async def auth_refresh(request: Request) -> Any:
    if not _is_loopback(request):
        return _error(403, "login refresh is only available on the local computer")
    await auth_manager.refresh_qr()
    return JSONResponse(_auth_status_payload(), headers={"Cache-Control": "no-store"})


@app.post("/auth/relogin")
async def auth_relogin(request: Request) -> Any:
    if not _is_loopback(request):
        return _error(403, "login is only available on the local computer")
    if not _manual_cookie_header():
        await auth_manager.force_relogin()
    return JSONResponse(_auth_status_payload(), headers={"Cache-Control": "no-store"})


AUTH_PAGE_HTML = """<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>闻道 Web2API 登录</title>
  <style>
    :root { color-scheme: light; --ink:#172036; --muted:#667085; --brand:#5b3ee8; }
    * { box-sizing: border-box; }
    body { margin:0; min-height:100vh; display:grid; place-items:center;
      font-family:"Microsoft YaHei UI","Segoe UI",sans-serif;
      background:radial-gradient(circle at 20% 10%,#eae4ff 0,transparent 42%),
                 linear-gradient(145deg,#f7f8fc,#eef4ff); color:var(--ink); }
    main { width:min(92vw,520px); padding:38px; border-radius:28px; background:#ffffffed;
      box-shadow:0 24px 80px #243b6b24; text-align:center; backdrop-filter:blur(12px); }
    .mark { width:58px; height:58px; margin:0 auto 16px; border-radius:18px;
      display:grid; place-items:center; color:white; font-size:26px; font-weight:700;
      background:linear-gradient(135deg,#795cff,#4d2bd8); box-shadow:0 10px 28px #5b3ee855; }
    h1 { font-size:25px; margin:0 0 8px; }
    .sub { color:var(--muted); line-height:1.65; margin:0 auto 24px; max-width:420px; }
    .qr-wrap { width:268px; height:268px; margin:0 auto; border-radius:22px; padding:14px;
      border:1px solid #e5e9f2; background:#fff; box-shadow:0 12px 34px #233d6a18;
      position:relative; display:grid; place-items:center; }
    .qr-wrap.collapsed { display:none; }
    .success-mark { width:88px; height:88px; margin:6px auto 0; border-radius:50%;
      place-items:center; display:none; color:#0d9b68; background:#e7fbf2;
      border:1px solid #b8f0d8; box-shadow:0 12px 34px #1a9d6f1c;
      font-size:42px; font-weight:800; }
    #qr { width:100%; height:100%; object-fit:contain; display:none; }
    #spinner { width:38px; height:38px; border:4px solid #e5e1ff; border-top-color:var(--brand);
      border-radius:50%; animation:spin 0.9s linear infinite; }
    @keyframes spin { to { transform:rotate(360deg); } }
    .badge { display:inline-block; margin-top:20px; padding:8px 14px; border-radius:999px;
      color:#4431aa; background:#f0edff; font-weight:600; font-size:14px; }
    .message { margin-top:12px; color:#475467; min-height:24px; }
    .ok { color:#087443; font-weight:700; }
    .actions { display:flex; justify-content:center; gap:10px; margin-top:22px; flex-wrap:wrap; }
    button { border:0; border-radius:12px; padding:10px 16px; cursor:pointer;
      background:#ece9ff; color:#4029b7; font:inherit; font-weight:600; }
    button.primary { background:var(--brand); color:#fff; }
    .file { color:#98a2b3; font-size:12px; margin-top:20px; overflow-wrap:anywhere; }
  </style>
</head>
<body>
<main>
  <div class="mark">闻</div>
  <h1>闻道 Web2API</h1>
  <p class="sub">本地缓存仍有效时会直接启动，不会再要求扫码。只有首次使用、Cookie 过期或登录被撤销时，才需要重新验证。</p>
  <div class="qr-wrap" id="qrWrap"><div id="spinner"></div><img id="qr" alt="学习通扫码登录二维码"></div>
  <div class="success-mark" id="successMark">✓</div>
  <div id="badge" class="badge">正在检查登录状态…</div>
  <div id="message" class="message"></div>
  <div class="actions">
    <button id="refresh" type="button">刷新二维码</button>
    <button id="relogin" type="button">切换账号 / 重新扫码</button>
  </div>
  <div id="file" class="file"></div>
</main>
<script>
  const qr = document.getElementById('qr');
  const qrWrap = document.getElementById('qrWrap');
  const successMark = document.getElementById('successMark');
  const spinner = document.getElementById('spinner');
  const badge = document.getElementById('badge');
  const message = document.getElementById('message');
  const refresh = document.getElementById('refresh');
  const relogin = document.getElementById('relogin');
  const file = document.getElementById('file');
  let timer = null;
  let currentRevision = -1;

  function render(data) {
    badge.textContent = data.phase === 'authenticated' ? '登录有效' : '等待扫码登录';
    badge.classList.toggle('ok', !!data.ok);
    message.textContent = data.message || '';
    message.classList.toggle('ok', !!data.ok);
    file.textContent = data.cache_path ? '加密缓存：' + data.cache_path : '';
    relogin.hidden = !data.ok;
    refresh.disabled = !!data.ok;
    successMark.style.display = data.ok ? 'grid' : 'none';
    if (data.qr_available) {
      qrWrap.classList.remove('collapsed');
      spinner.style.display = 'none';
      qr.style.display = 'block';
      if (currentRevision !== data.qr_revision) {
        currentRevision = data.qr_revision;
        qr.src = '/auth/qr.png?v=' + data.qr_revision;
      }
    } else {
      qr.style.display = 'none';
      qr.removeAttribute('src');
      qrWrap.classList.toggle('collapsed', !!data.ok);
      spinner.style.display = data.ok ? 'none' : 'block';
      currentRevision = -1;
    }
  }

  async function poll() {
    clearTimeout(timer);
    try {
      const response = await fetch('/auth/status', {cache:'no-store'});
      const data = await response.json();
      render(data);
      if (data.ok) return;
    } catch (_) {
      badge.textContent = '本地网关暂时不可用';
    }
    timer = setTimeout(poll, 1500);
  }

  refresh.addEventListener('click', async () => {
    await fetch('/auth/refresh', {method:'POST'});
    currentRevision = -1;
    poll();
  });
  relogin.addEventListener('click', async () => {
    await fetch('/auth/relogin', {method:'POST'});
    currentRevision = -1;
    poll();
  });
  poll();
</script>
</body>
</html>"""


@app.get("/healthz")
async def healthz() -> dict[str, Any]:
    settings = load_settings()
    problem = _configured(settings)
    result: dict[str, Any] = {
        "ok": problem is None,
        "upstream": "wendao.libsp.net",
        "problem": problem,
    }
    if not _manual_cookie_header():
        result["auth"] = auth_manager.public_status()
    return result


@app.get("/v1/models")
async def list_models(request: Request) -> Any:
    settings = load_settings()
    if not _is_authorized(request, settings):
        return _error(401, "invalid gateway API key", "authentication_error", "invalid_api_key")
    return {
        "object": "list",
        "data": [
            {
                "id": settings.public_model,
                "object": "model",
                "created": 0,
                "owned_by": "wendao",
            }
        ],
    }


@app.post("/v1/chat/completions")
@app.post("/chat/completions")
async def chat_completions(request: Request) -> Any:
    settings = load_settings()
    if not _is_authorized(request, settings):
        return _error(401, "invalid gateway API key", "authentication_error", "invalid_api_key")
    problem = _configured(settings)
    if problem:
        if not _manual_cookie_header():
            return _authentication_required()
        return _error(503, problem, "configuration_error", "not_configured")

    try:
        body = await request.json()
    except Exception:
        return _error(400, "request body must be valid JSON")
    if not isinstance(body, dict):
        return _error(400, "request body must be a JSON object")

    try:
        prompt = flatten_messages(body.get("messages"))
    except ValueError as exc:
        return _error(400, str(exc))

    requested_model = body.get("model")
    public_model = (
        requested_model.strip()
        if isinstance(requested_model, str) and requested_model.strip()
        else settings.public_model
    )
    upstream_payload = {
        "message": prompt,
        "enable_critique": settings.enable_critique,
        "session_id": str(uuid.uuid4()),
        "turn_id": str(uuid.uuid4()),
        "workspace_id": settings.workspace_id,
        "model_id": settings.model_id,
    }
    headers = {
        # WenDao returns HTTP 200 + a JSON error when Accept is text/event-stream.
        # The browser and the verified direct request use the generic fetch value.
        "Accept": "*/*",
        "Content-Type": "application/json;charset=UTF-8;text/event-stream",
        "Origin": "https://wendao.libsp.net",
        "Referer": "https://wendao.libsp.net/",
        "User-Agent": "wendao-web2api/0.1",
        "X-Requested-With": "XMLHttpRequest",
        "login_type": "front",
        "credentials": "include",
        "Cookie": settings.cookie_header,
    }

    client = _new_client(settings)
    upstream_request = client.build_request(
        "POST",
        UPSTREAM_URL,
        headers=headers,
        content=json.dumps(upstream_payload, ensure_ascii=False).encode("utf-8"),
    )
    try:
        upstream = await client.send(upstream_request, stream=True)
    except httpx.HTTPError:
        await client.aclose()
        return _error(502, "could not connect to WenDao", "upstream_error", "upstream_unreachable")

    if upstream.status_code != 200:
        raw = await upstream.aread()
        await upstream.aclose()
        await client.aclose()
        message = _upstream_error_text(raw)
        if upstream.status_code in {401, 403}:
            if not _manual_cookie_header():
                await auth_manager.force_relogin("闻道登录已失效，请重新扫码")
                return _authentication_required()
            return _error(
                502,
                f"WenDao rejected the stored session; refresh the cookie ({message})",
                "upstream_error",
                "upstream_auth_failed",
            )
        return _error(
            502,
            f"WenDao returned HTTP {upstream.status_code}: {message}",
            "upstream_error",
            "upstream_http_error",
        )

    content_type = upstream.headers.get("content-type", "").lower()
    if not content_type.startswith("text/event-stream"):
        raw = await upstream.aread()
        await upstream.aclose()
        await client.aclose()
        message = _upstream_error_text(raw)
        lowered = message.lower()
        if not _manual_cookie_header() and any(
            marker in lowered
            for marker in (
                "未登录",
                "登录失效",
                "登录已失效",
                "登录过期",
                "登录已过期",
                "unauthorized",
                "authentication required",
            )
        ):
            await auth_manager.force_relogin("闻道登录已失效，请重新扫码")
            return _authentication_required()
        return _error(
            502,
            f"WenDao returned a non-SSE response: {message}",
            "upstream_error",
            "upstream_not_sse",
        )

    if body.get("stream") is True:
        stream_options = body.get("stream_options")
        include_usage = bool(
            isinstance(stream_options, dict) and stream_options.get("include_usage")
        )
        return StreamingResponse(
            stream_openai(
                upstream,
                client,
                public_model,
                include_usage,
                settings.include_reasoning,
            ),
            media_type="text/event-stream",
            headers={
                "Cache-Control": "no-cache",
                "X-Accel-Buffering": "no",
            },
        )

    try:
        result = await collect_openai(
            upstream,
            public_model,
            settings.include_reasoning,
        )
    except (httpx.HTTPError, UpstreamStreamError) as exc:
        detail = str(exc)[:500] if isinstance(exc, UpstreamStreamError) else "upstream stream failed"
        return _error(502, detail, "upstream_error", "upstream_stream_error")
    finally:
        await upstream.aclose()
        await client.aclose()
    return JSONResponse(content=result)
