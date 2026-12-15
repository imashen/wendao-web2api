from __future__ import annotations

import asyncio
import base64
import ctypes
import hashlib
import inspect
import json
import os
import re
import time
from dataclasses import asdict, dataclass, replace
from html.parser import HTMLParser
from pathlib import Path
from typing import Any, Awaitable, Callable
from urllib.parse import parse_qs, quote, urlsplit

import httpx


WENDAO_ORIGIN = "https://wendao.libsp.net"
PASSPORT_ORIGIN = "https://passport2.chaoxing.com"
DEFAULT_MODEL_ID = "e7da8ee2-cf38-11ef-82ce-0242ac110002"
USER_AGENT = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
    "AppleWebKit/537.36 (KHTML, like Gecko) "
    "Chrome/159.0.0.0 Safari/537.36 Edg/159.0.0.0"
)


class AuthError(RuntimeError):
    pass


class SecretProtectionError(AuthError):
    pass


class _DataBlob(ctypes.Structure):
    _fields_ = [
        ("cbData", ctypes.c_uint32),
        ("pbData", ctypes.POINTER(ctypes.c_ubyte)),
    ]


class DpapiProtector:
    """Encrypt cached credentials for the current Windows user."""

    _CRYPTPROTECT_UI_FORBIDDEN = 0x01
    _CRYPTPROTECT_LOCAL_MACHINE = 0x04

    def __init__(self) -> None:
        if os.name != "nt":
            raise SecretProtectionError("DPAPI credential storage requires Windows")
        self._crypt32 = ctypes.windll.crypt32
        self._kernel32 = ctypes.windll.kernel32
        self._crypt32.CryptProtectData.argtypes = [
            ctypes.POINTER(_DataBlob),
            ctypes.c_wchar_p,
            ctypes.POINTER(_DataBlob),
            ctypes.c_void_p,
            ctypes.c_void_p,
            ctypes.c_uint32,
            ctypes.POINTER(_DataBlob),
        ]
        self._crypt32.CryptProtectData.restype = ctypes.c_int
        self._crypt32.CryptUnprotectData.argtypes = [
            ctypes.POINTER(_DataBlob),
            ctypes.POINTER(ctypes.c_wchar_p),
            ctypes.POINTER(_DataBlob),
            ctypes.c_void_p,
            ctypes.c_void_p,
            ctypes.c_uint32,
            ctypes.POINTER(_DataBlob),
        ]
        self._crypt32.CryptUnprotectData.restype = ctypes.c_int
        self._kernel32.LocalFree.argtypes = [ctypes.c_void_p]
        self._kernel32.LocalFree.restype = ctypes.c_void_p

    @staticmethod
    def _input_blob(value: bytes) -> tuple[_DataBlob, Any]:
        buffer = ctypes.create_string_buffer(value, len(value))
        pointer = ctypes.cast(buffer, ctypes.POINTER(ctypes.c_ubyte))
        return _DataBlob(len(value), pointer), buffer

    def protect(self, value: bytes) -> bytes:
        input_blob, _buffer = self._input_blob(value)
        output_blob = _DataBlob()
        ok = self._crypt32.CryptProtectData(
            ctypes.byref(input_blob),
            "WenDao Web2API login",
            None,
            None,
            None,
            self._CRYPTPROTECT_UI_FORBIDDEN,
            ctypes.byref(output_blob),
        )
        if not ok:
            raise SecretProtectionError(f"DPAPI encryption failed: {ctypes.WinError()}")
        try:
            return ctypes.string_at(output_blob.pbData, output_blob.cbData)
        finally:
            self._kernel32.LocalFree(output_blob.pbData)

    def unprotect(self, value: bytes) -> bytes:
        input_blob, _buffer = self._input_blob(value)
        output_blob = _DataBlob()
        ok = self._crypt32.CryptUnprotectData(
            ctypes.byref(input_blob),
            None,
            None,
            None,
            None,
            self._CRYPTPROTECT_UI_FORBIDDEN,
            ctypes.byref(output_blob),
        )
        if not ok:
            raise SecretProtectionError(f"DPAPI decryption failed: {ctypes.WinError()}")
        try:
            return ctypes.string_at(output_blob.pbData, output_blob.cbData)
        finally:
            self._kernel32.LocalFree(output_blob.pbData)


@dataclass(frozen=True)
class AuthCredentials:
    cookie_header: str
    workspace_id: str
    model_id: str
    expires_at: float | None = None
    authorized_at: float | None = None
    account_fingerprint: str | None = None


class _HiddenInputs(HTMLParser):
    def __init__(self) -> None:
        super().__init__()
        self.values: dict[str, str] = {}

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag.lower() != "input":
            return
        values = dict(attrs)
        element_id = values.get("id")
        value = values.get("value")
        if element_id and value is not None:
            self.values[element_id] = value


def default_cache_path() -> Path:
    configured = os.getenv("WENDAO_AUTH_CACHE", "").strip()
    if configured:
        return Path(configured).expanduser()
    config_dir = os.getenv("WENDAO_CONFIG_DIR", "").strip()
    if config_dir:
        return Path(config_dir).expanduser() / "auth.json"
    return Path(__file__).resolve().parent / "config" / "auth.json"


def _env_float(name: str, default: float) -> float:
    try:
        return float(os.getenv(name, str(default)))
    except ValueError:
        return default


class AuthManager:
    def __init__(
        self,
        cache_path: Path | None = None,
        transport: httpx.AsyncBaseTransport | None = None,
        protector: DpapiProtector | None = None,
    ) -> None:
        self.cache_path = cache_path or default_cache_path()
        self.transport = transport
        self.protector = protector or DpapiProtector()
        self.poll_interval = _env_float("WENDAO_QR_POLL_SECONDS", 2.0)
        self.check_interval = _env_float("WENDAO_AUTH_CHECK_SECONDS", 900.0)
        self.expiry_skew = 60.0
        self._client: httpx.AsyncClient | None = None
        self._qr_client: httpx.AsyncClient | None = None
        self._worker: asyncio.Task[None] | None = None
        self._maintenance: asyncio.Task[None] | None = None
        self._refresh_event = asyncio.Event()
        self._credentials: AuthCredentials | None = None
        self._phase = "starting"
        self._message = "正在检查本地登录状态"
        self._account_name = ""
        self._qr_image: bytes | None = None
        self._qr_content_type = "image/jpeg"
        self._qr_revision = 0
        self._qr_created_at = 0.0
        self._qr_uuid = ""
        self._qr_enc = ""
        self._qr_fid = ""
        self._authorization_url = ""
        self._callback_url = ""
        self._refresh_requested = False
        self._closed = False
        self._login_notified = False
        self._login_callback: Callable[[], Awaitable[None] | None] | None = None
        self._last_server_check = 0.0

    def set_login_callback(
        self, callback: Callable[[], Awaitable[None] | None]
    ) -> None:
        self._login_callback = callback

    def _new_client(self, follow_redirects: bool) -> httpx.AsyncClient:
        kwargs: dict[str, Any] = {
            "timeout": httpx.Timeout(30.0, connect=15.0),
            "follow_redirects": follow_redirects,
        }
        if self.transport is not None:
            kwargs["transport"] = self.transport
        return httpx.AsyncClient(**kwargs)

    @property
    def credentials(self) -> AuthCredentials | None:
        return self._credentials

    @property
    def needs_login(self) -> bool:
        return self._phase != "authenticated"

    @property
    def qr_image(self) -> tuple[bytes, str, int] | None:
        if not self._qr_image:
            return None
        return self._qr_image, self._qr_content_type, self._qr_revision

    def public_status(self) -> dict[str, Any]:
        return {
            "ok": self._phase == "authenticated",
            "phase": self._phase,
            "message": self._message,
            "account": self._account_name,
            "qr_available": bool(self._qr_image and self._phase in {"waiting_scan", "scanned"}),
            "qr_revision": self._qr_revision,
            "qr_age_seconds": round(time.monotonic() - self._qr_created_at, 1)
            if self._qr_created_at
            else None,
            "cookie_expires_at": self._credentials.expires_at
            if self._credentials
            else None,
            "cache_path": str(self.cache_path),
        }

    def _set_state(self, phase: str, message: str) -> None:
        self._phase = phase
        self._message = message

    async def initialize(self) -> bool:
        self._closed = False
        self._client = self._new_client(follow_redirects=False)
        cached = self._load_cache()

        if cached and self._has_unexpired_cookie(cached):
            try:
                identity = await self._validate_authorization(cached.cookie_header)
            except httpx.HTTPError:
                self._credentials = cached
                self._set_state("authenticated", "已加载本地登录，闻道暂时无法连接")
                self._last_server_check = time.time()
                self._start_maintenance()
                return True

            if identity:
                try:
                    workspace = await self._ensure_workspace(
                        cached.cookie_header,
                        cached.workspace_id,
                        cached.account_fingerprint == identity,
                    )
                    credentials = replace(
                        cached,
                        workspace_id=workspace,
                        model_id=os.getenv("WENDAO_MODEL_ID", "").strip()
                        or cached.model_id
                        or DEFAULT_MODEL_ID,
                        account_fingerprint=identity,
                    )
                    self._save_cache(credentials)
                    self._credentials = credentials
                    self._account_name = ""
                    self._set_state("authenticated", "本地登录仍有效，无需重新扫码")
                    self._last_server_check = time.time()
                    self._start_maintenance()
                    return True
                except httpx.HTTPError:
                    self._credentials = cached
                    self._set_state("authenticated", "已加载本地登录，工作空间将稍后重试")
                    self._last_server_check = time.time()
                    self._start_maintenance()
                    return True

        await self._begin_login("需要扫码登录，登录成功后会自动继续")
        return False

    async def force_relogin(self, reason: str = "正在切换账号，请重新扫码") -> None:
        self._credentials = None
        if self._maintenance and not self._maintenance.done():
            self._maintenance.cancel()
        if self._worker and not self._worker.done():
            self._refresh_requested = True
            self._refresh_event.set()
            self._set_state("starting", reason)
            return
        await self._begin_login(reason)

    async def refresh_qr(self) -> None:
        if self._credentials:
            return
        if self._worker and not self._worker.done():
            self._refresh_requested = True
            self._refresh_event.set()
            self._set_state("starting", "正在刷新二维码")
        else:
            await self._begin_login("正在重新获取二维码")

    async def _begin_login(self, message: str) -> None:
        self._set_state("starting", message)
        self._qr_image = None
        self._account_name = ""
        self._refresh_requested = False
        self._refresh_event.clear()
        if not self._worker or self._worker.done():
            self._worker = asyncio.create_task(self._login_worker_loop())
        if not self._login_notified:
            self._login_notified = True
            await self._notify_login_required()

    async def _notify_login_required(self) -> None:
        if self._login_callback is None:
            return
        result = self._login_callback()
        if inspect.isawaitable(result):
            await result

    async def _login_worker_loop(self) -> None:
        try:
            while not self._closed and not self._credentials:
                self._refresh_requested = False
                try:
                    await self._create_qr_session()
                    while (
                        not self._closed
                        and not self._credentials
                        and not self._refresh_requested
                    ):
                        if time.monotonic() - self._qr_created_at >= 140:
                            break
                        outcome = await self._poll_qr_once()
                        if outcome == "success":
                            await self._complete_login()
                            break
                        if outcome in {"expired", "cancel", "error"}:
                            break
                        try:
                            await asyncio.wait_for(
                                self._refresh_event.wait(), timeout=self.poll_interval
                            )
                        except TimeoutError:
                            pass
                except asyncio.CancelledError:
                    raise
                except httpx.HTTPError:
                    self._set_state("error", "暂时无法连接登录服务，正在自动重试")
                except AuthError as exc:
                    self._set_state("error", str(exc))
                finally:
                    await self._close_qr_client()
                    self._qr_image = None

                if self._credentials or self._closed:
                    break
                if not self._refresh_requested:
                    try:
                        await asyncio.wait_for(self._refresh_event.wait(), timeout=2.0)
                    except TimeoutError:
                        pass
        finally:
            await self._close_qr_client()

    async def _create_qr_session(self) -> None:
        await self._close_qr_client()
        self._qr_client = self._new_client(follow_redirects=True)
        self._qr_image = None
        self._account_name = ""
        self._refresh_event.clear()
        self._refresh_requested = False
        self._set_state("starting", "正在获取登录二维码")

        response = await self._qr_client.get(
            f"{WENDAO_ORIGIN}/api/user/current_auth_link",
            headers={
                "Accept": "*/*",
                "X-Requested-With": "XMLHttpRequest",
                "login_type": "front",
                "User-Agent": USER_AGENT,
            },
        )
        response.raise_for_status()
        link_payload = response.json()
        authorization_url = (link_payload.get("data") or {}).get("authorization_url")
        if link_payload.get("code") != 200 or not isinstance(authorization_url, str):
            raise AuthError("闻道没有返回可用的登录地址")
        auth_parts = urlsplit(authorization_url)
        if auth_parts.scheme != "https" or not (
            auth_parts.hostname == "chaoxing.com"
            or (auth_parts.hostname or "").endswith(".chaoxing.com")
        ):
            raise AuthError("闻道返回了不在预期域名的登录地址")
        self._authorization_url = authorization_url
        refer_values = parse_qs(auth_parts.query).get("refer") or []
        callback_url = refer_values[0] if refer_values else ""
        callback_parts = urlsplit(callback_url)
        if callback_parts.scheme != "https" or callback_parts.hostname != "wendao.libsp.net":
            callback_url = f"{WENDAO_ORIGIN}/api/user/toLogin"
        self._callback_url = callback_url

        login_response = await self._qr_client.get(
            authorization_url,
            headers={"Accept": "text/html,application/xhtml+xml,*/*", "User-Agent": USER_AGENT},
        )
        login_response.raise_for_status()
        parser = _HiddenInputs()
        parser.feed(login_response.text)
        hidden = parser.values
        uuid_value = hidden.get("uuid", "")
        enc_value = hidden.get("enc", "")
        fid_value = hidden.get("fid") or (parse_qs(auth_parts.query).get("fid") or [""])[0]
        if not uuid_value or not enc_value or not fid_value:
            raise AuthError("登录页结构发生变化，无法取得二维码参数")

        qr_response = await self._qr_client.get(
            f"{PASSPORT_ORIGIN}/createqr",
            params={"uuid": uuid_value, "fid": fid_value},
            headers={
                "Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
                "Referer": authorization_url,
                "User-Agent": USER_AGENT,
            },
        )
        qr_response.raise_for_status()
        content_type = qr_response.headers.get("content-type", "").lower()
        if not content_type.startswith("image/") or len(qr_response.content) < 200:
            raise AuthError("登录服务没有返回二维码图片")

        self._qr_uuid = uuid_value
        self._qr_enc = enc_value
        self._qr_fid = fid_value
        self._qr_image = qr_response.content
        self._qr_content_type = content_type.split(";")[0]
        self._qr_created_at = time.monotonic()
        self._qr_revision += 1
        self._set_state("waiting_scan", "请使用学习通 App 扫码登录")

    async def _poll_qr_once(self) -> str:
        if self._qr_client is None:
            return "error"
        response = await self._qr_client.post(
            f"{PASSPORT_ORIGIN}/getauthstatus/v2",
            data={
                "enc": self._qr_enc,
                "uuid": self._qr_uuid,
                "doubleFactorLogin": "0",
                "forbidotherlogin": "0",
            },
            headers={
                "Accept": "*/*",
                "Content-Type": "application/x-www-form-urlencoded; charset=UTF-8",
                "Origin": PASSPORT_ORIGIN,
                "Referer": self._authorization_url,
                "User-Agent": USER_AGENT,
                "X-Requested-With": "XMLHttpRequest",
            },
        )
        response.raise_for_status()
        try:
            payload = response.json()
        except ValueError as exc:
            raise AuthError("登录状态响应格式发生变化") from exc

        if payload.get("status") is True or str(payload.get("status")).lower() == "true":
            self._set_state("confirming", "已确认登录，正在获取闻道凭证")
            return "success"

        status_type = str(payload.get("type", ""))
        if status_type == "4":
            nickname = str(payload.get("nickname") or "").strip()
            self._account_name = nickname[:80]
            self._set_state("scanned", "已扫码，请在手机学习通上点击确认")
            return "scanned"
        if status_type == "2":
            self._set_state("starting", "二维码已过期，正在自动刷新")
            return "expired"
        if status_type == "6":
            self._set_state("starting", "手机端已取消，正在刷新二维码")
            return "cancel"
        if status_type == "7":
            message = str(payload.get("mes") or "扫码登录未通过").strip()[:120]
            self._set_state("starting", f"{message}，正在刷新二维码")
            return "error"
        if status_type == "3":
            if self._phase not in {"scanned", "confirming"}:
                self._set_state("waiting_scan", "请使用学习通 App 扫码登录")
            return "pending"

        self._set_state("waiting_scan", "等待手机端确认登录")
        return "pending"

    async def _complete_login(self) -> None:
        if self._qr_client is None:
            raise AuthError("登录会话已关闭")
        callback = await self._qr_client.get(
            self._callback_url,
            headers={"Accept": "text/html,application/xhtml+xml,*/*", "User-Agent": USER_AGENT},
        )
        callback.raise_for_status()

        cookie_value = ""
        cookie_expires: float | None = None
        for cookie in self._qr_client.cookies.jar:
            if cookie.name == "Authorization" and cookie.domain.lstrip(".") == "wendao.libsp.net":
                cookie_value = cookie.value
                cookie_expires = float(cookie.expires) if cookie.expires else None
                break
        cookie_header = f"Authorization={cookie_value}" if cookie_value else ""
        if not cookie_header:
            raise AuthError("扫码成功但未取得闻道登录 Cookie，正在刷新二维码")

        identity = await self._validate_authorization(cookie_header)
        if not identity:
            raise AuthError("闻道未接受新登录凭证，正在刷新二维码")
        previous = self._credentials or self._load_cache()
        same_account = bool(
            previous and previous.account_fingerprint and previous.account_fingerprint == identity
        )
        prior_workspace = os.getenv("WENDAO_WORKSPACE_ID", "").strip()
        if not prior_workspace and previous and same_account:
            prior_workspace = previous.workspace_id
        workspace_id = await self._ensure_workspace(
            cookie_header, prior_workspace, same_account
        )
        now = time.time()
        credentials = AuthCredentials(
            cookie_header=cookie_header,
            workspace_id=workspace_id,
            model_id=os.getenv("WENDAO_MODEL_ID", "").strip() or DEFAULT_MODEL_ID,
            expires_at=cookie_expires,
            authorized_at=now,
            account_fingerprint=identity,
        )
        self._save_cache(credentials)
        self._credentials = credentials
        self._account_name = ""
        self._login_notified = False
        self._set_state("authenticated", "登录成功，网关已经可以使用")
        self._last_server_check = now
        self._start_maintenance()

    def _auth_headers(self, cookie_header: str) -> dict[str, str]:
        return {
            "Accept": "*/*",
            "X-Requested-With": "XMLHttpRequest",
            "login_type": "front",
            "User-Agent": USER_AGENT,
            "Cookie": cookie_header,
        }

    async def _validate_authorization(self, cookie_header: str) -> str | None:
        if self._client is None:
            self._client = self._new_client(follow_redirects=False)
        response = await self._client.get(
            f"{WENDAO_ORIGIN}/api/user", headers=self._auth_headers(cookie_header)
        )
        if response.status_code in {401, 403}:
            return None
        response.raise_for_status()
        try:
            payload = response.json()
        except ValueError:
            return None
        data = payload.get("data")
        if payload.get("code") != 200 or not isinstance(data, dict):
            return None
        if (
            data.get("nick_name") == "IP_LOGIN_USER"
            or data.get("username") == "ip访问默认用户"
            or not data.get("uid")
        ):
            return None
        stable_id = str(data.get("id") or data.get("uid") or "")
        if not stable_id:
            return None
        return hashlib.blake2s(stable_id.encode(), digest_size=12).hexdigest()

    async def _workspace_usable(self, cookie_header: str, workspace_id: str) -> bool:
        if not workspace_id:
            return False
        if self._client is None:
            self._client = self._new_client(follow_redirects=False)
        response = await self._client.get(
            f"{WENDAO_ORIGIN}/api/workspace/{quote(workspace_id)}/resources",
            headers=self._auth_headers(cookie_header),
        )
        if response.status_code in {401, 403, 404}:
            return False
        response.raise_for_status()
        try:
            payload = response.json()
        except ValueError:
            return False
        return payload.get("code") == 200

    async def _acquire_workspace(self, cookie_header: str) -> str:
        if self._client is None:
            self._client = self._new_client(follow_redirects=False)
        headers = self._auth_headers(cookie_header)
        headers["Content-Type"] = "application/json"
        response = await self._client.post(
            f"{WENDAO_ORIGIN}/api/workspace/acquire_temp_workspace",
            headers=headers,
            content=b"{}",
        )
        response.raise_for_status()
        payload = response.json()
        workspace_id = (payload.get("data") or {}).get("id")
        if payload.get("code") != 200 or not isinstance(workspace_id, str):
            raise AuthError("登录成功，但无法创建闻道工作空间")
        return workspace_id

    async def _ensure_workspace(
        self, cookie_header: str, prior_workspace: str, same_account: bool
    ) -> str:
        candidates: list[str] = []
        configured = os.getenv("WENDAO_WORKSPACE_ID", "").strip()
        if configured:
            candidates.append(configured)
        if prior_workspace and (same_account or not candidates):
            candidates.append(prior_workspace)
        for candidate in candidates:
            if await self._workspace_usable(cookie_header, candidate):
                return candidate
        return await self._acquire_workspace(cookie_header)

    def _has_unexpired_cookie(self, credentials: AuthCredentials) -> bool:
        if not credentials.cookie_header.startswith("Authorization="):
            return False
        if credentials.expires_at and credentials.expires_at <= time.time() + self.expiry_skew:
            return False
        return True

    def _load_cache(self) -> AuthCredentials | None:
        try:
            raw = json.loads(self.cache_path.read_text(encoding="utf-8"))
            if raw.get("version") != 1 or raw.get("protector") != "dpapi":
                return None
            cookie_header = self.protector.unprotect(
                base64.b64decode(raw["cookie_blob"])
            ).decode("utf-8")
            return AuthCredentials(
                cookie_header=cookie_header,
                workspace_id=str(raw.get("workspace_id") or ""),
                model_id=str(raw.get("model_id") or DEFAULT_MODEL_ID),
                expires_at=float(raw["expires_at"]) if raw.get("expires_at") else None,
                authorized_at=float(raw["authorized_at"])
                if raw.get("authorized_at")
                else None,
                account_fingerprint=raw.get("account_fingerprint"),
            )
        except (FileNotFoundError, KeyError, ValueError, json.JSONDecodeError, SecretProtectionError):
            return None

    def _save_cache(self, credentials: AuthCredentials) -> None:
        self.cache_path.parent.mkdir(parents=True, exist_ok=True)
        metadata = asdict(credentials)
        cookie_header = metadata.pop("cookie_header")
        document = {
            "version": 1,
            "protector": "dpapi",
            **metadata,
            "cookie_blob": base64.b64encode(
                self.protector.protect(cookie_header.encode("utf-8"))
            ).decode("ascii"),
        }
        temporary = self.cache_path.with_suffix(self.cache_path.suffix + ".tmp")
        temporary.write_text(
            json.dumps(document, ensure_ascii=False, indent=2), encoding="utf-8"
        )
        os.replace(temporary, self.cache_path)

    def _start_maintenance(self) -> None:
        if self._maintenance and not self._maintenance.done():
            self._maintenance.cancel()
        self._maintenance = asyncio.create_task(self._maintenance_loop())

    async def _maintenance_loop(self) -> None:
        try:
            while not self._closed and self._credentials:
                await asyncio.sleep(min(60.0, max(5.0, self.check_interval)))
                credentials = self._credentials
                if not credentials:
                    return
                now = time.time()
                if credentials.expires_at and credentials.expires_at <= now + self.expiry_skew:
                    await self._begin_login("登录凭证已过期，请重新扫码")
                    return
                if now - self._last_server_check < self.check_interval:
                    continue
                try:
                    identity = await self._validate_authorization(credentials.cookie_header)
                except httpx.HTTPError:
                    continue
                if identity:
                    self._last_server_check = now
                    continue
                await self._begin_login("闻道登录已失效，请重新扫码")
                return
        except asyncio.CancelledError:
            raise

    async def _close_qr_client(self) -> None:
        if self._qr_client is not None:
            await self._qr_client.aclose()
            self._qr_client = None

    async def close(self) -> None:
        self._closed = True
        tasks = [task for task in (self._worker, self._maintenance) if task]
        for task in tasks:
            task.cancel()
        for task in tasks:
            try:
                await task
            except (asyncio.CancelledError, Exception):
                pass
        await self._close_qr_client()
        if self._client is not None:
            await self._client.aclose()
            self._client = None
