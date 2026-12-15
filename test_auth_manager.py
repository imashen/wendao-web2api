import asyncio
import json
import time
from email.utils import formatdate
from urllib.parse import quote

import httpx

from auth_manager import AuthCredentials, AuthManager, DEFAULT_MODEL_ID


class PassportScenario:
    def __init__(self) -> None:
        self.polls = 0
        self.login_page_requests = 0
        self.workspace_acquires = 0
        self.validations = 0
        self.qr_requests = 0
        self.cookie_expires = int(time.time()) + 3600

    def handler(self, request: httpx.Request) -> httpx.Response:
        url = str(request.url)
        host = request.url.host
        path = request.url.path

        if host == "wendao.libsp.net" and path == "/api/user/current_auth_link":
            callback = quote("https://wendao.libsp.net/api/user/toLogin", safe="")
            return httpx.Response(
                200,
                json={
                    "code": 200,
                    "data": {
                        "auth_type": "PASSPORT_OAUTH2",
                        "authorization_url": (
                            "https://passport2.chaoxing.com/login?"
                            f"fid=353117&refer={callback}&loginType=4"
                        ),
                    },
                },
            )
        if host == "passport2.chaoxing.com" and path == "/login":
            self.login_page_requests += 1
            return httpx.Response(
                200,
                headers={"set-cookie": "JSESSIONID=passport-session; Path=/; HttpOnly"},
                text=(
                    '<input type="hidden" value="qr-uuid" id="uuid">'
                    '<input type="hidden" value="qr-enc" id="enc">'
                    '<input type="hidden" value="353117" id="fid">'
                ),
            )
        if host == "passport2.chaoxing.com" and path == "/createqr":
            self.qr_requests += 1
            assert "JSESSIONID=passport-session" in request.headers.get("cookie", "")
            return httpx.Response(
                200,
                headers={"content-type": "image/jpeg"},
                content=b"\xff\xd8\xff" + b"q" * 400,
            )
        if host == "passport2.chaoxing.com" and path == "/getauthstatus/v2":
            self.polls += 1
            if self.polls == 1:
                payload = {"status": False, "type": "3", "mes": "未登录"}
            elif self.polls == 2:
                payload = {"status": False, "type": "4", "nickname": "测试用户"}
            else:
                payload = {"status": True}
            return httpx.Response(200, json=payload)
        if host == "wendao.libsp.net" and path == "/api/user/toLogin":
            return httpx.Response(
                302,
                headers=[
                    ("location", "/"),
                    (
                        "set-cookie",
                        "Authorization=new-cookie-value; Path=/; Domain=wendao.libsp.net; "
                        f"Expires={formatdate(self.cookie_expires, usegmt=True)}; "
                        "HttpOnly; Secure",
                    ),
                ],
            )
        if host == "wendao.libsp.net" and path == "/":
            return httpx.Response(200, text="home")
        if host == "wendao.libsp.net" and path == "/api/user":
            self.validations += 1
            if "Authorization=new-cookie-value" in request.headers.get("cookie", ""):
                return httpx.Response(
                    200,
                    json={
                        "code": 200,
                        "data": {
                            "id": "real-user-id",
                            "uid": "real-user-id",
                            "username": "real-user",
                            "nick_name": "测试用户",
                        },
                    },
                )
            return httpx.Response(
                200,
                json={
                    "code": 200,
                    "data": {
                        "id": "anonymous-id",
                        "uid": None,
                        "username": "ip访问默认用户",
                        "nick_name": "IP_LOGIN_USER",
                    },
                },
            )
        if host == "wendao.libsp.net" and path.endswith("/resources"):
            if path == "/api/workspace/workspace-new/resources":
                return httpx.Response(200, json={"code": 200, "data": []})
            return httpx.Response(404, json={"code": 404})
        if host == "wendao.libsp.net" and path == "/api/workspace/acquire_temp_workspace":
            self.workspace_acquires += 1
            return httpx.Response(
                200, json={"code": 200, "data": {"id": "workspace-new"}}
            )
        raise AssertionError(f"unexpected request: {request.method} {url}")


async def _wait_ready(manager: AuthManager, timeout: float = 3.0) -> None:
    deadline = asyncio.get_running_loop().time() + timeout
    while manager.credentials is None:
        if asyncio.get_running_loop().time() > deadline:
            raise AssertionError(manager.public_status())
        await asyncio.sleep(0.02)


def test_qr_login_then_reuses_unexpired_dpapi_cache(tmp_path, monkeypatch):
    async def run() -> None:
        monkeypatch.setenv("WENDAO_QR_POLL_SECONDS", "0.01")
        monkeypatch.setenv("WENDAO_AUTH_CHECK_SECONDS", "3600")
        monkeypatch.delenv("WENDAO_WORKSPACE_ID", raising=False)
        monkeypatch.delenv("WENDAO_MODEL_ID", raising=False)
        cache = tmp_path / "auth.json"
        scenario = PassportScenario()
        manager = AuthManager(
            cache_path=cache, transport=httpx.MockTransport(scenario.handler)
        )
        try:
            assert await manager.initialize() is False
            await _wait_ready(manager)
            assert manager.public_status()["ok"] is True
            assert manager.public_status()["phase"] == "authenticated"
            assert scenario.polls == 3
            assert scenario.login_page_requests == 1
            assert scenario.workspace_acquires == 1
            credentials = manager.credentials
            assert credentials is not None
            assert credentials.cookie_header == "Authorization=new-cookie-value"
            assert credentials.workspace_id == "workspace-new"
            assert credentials.model_id == DEFAULT_MODEL_ID

            raw_cache = cache.read_text(encoding="utf-8")
            assert "new-cookie-value" not in raw_cache
            stored = json.loads(raw_cache)
            assert stored["protector"] == "dpapi"
            assert stored["cookie_blob"]
        finally:
            await manager.close()

        second_scenario = PassportScenario()
        second = AuthManager(
            cache_path=cache,
            transport=httpx.MockTransport(second_scenario.handler),
        )
        try:
            assert await second.initialize() is True
            assert second.public_status()["ok"] is True
            assert second.credentials is not None
            assert second.credentials.cookie_header == "Authorization=new-cookie-value"
            assert second.credentials.workspace_id == "workspace-new"
            assert second_scenario.login_page_requests == 0
            assert second_scenario.qr_requests == 0
            assert second_scenario.polls == 0
            assert second_scenario.validations == 1
        finally:
            await second.close()

    asyncio.run(run())


def test_expired_cache_skips_network_validation_and_starts_qr(tmp_path, monkeypatch):
    async def run() -> None:
        monkeypatch.setenv("WENDAO_QR_POLL_SECONDS", "10")
        monkeypatch.setenv("WENDAO_AUTH_CHECK_SECONDS", "3600")
        monkeypatch.delenv("WENDAO_WORKSPACE_ID", raising=False)
        monkeypatch.delenv("WENDAO_MODEL_ID", raising=False)
        cache = tmp_path / "auth.json"
        scenario = PassportScenario()
        manager = AuthManager(
            cache_path=cache, transport=httpx.MockTransport(scenario.handler)
        )
        manager._save_cache(
            AuthCredentials(
                cookie_header="Authorization=expired-cookie",
                workspace_id="old-workspace",
                model_id=DEFAULT_MODEL_ID,
                expires_at=time.time() - 1,
                authorized_at=time.time() - 100,
                account_fingerprint="old-account",
            )
        )
        try:
            assert await manager.initialize() is False
            deadline = asyncio.get_running_loop().time() + 3
            while manager.qr_image is None:
                if asyncio.get_running_loop().time() > deadline:
                    raise AssertionError(manager.public_status())
                await asyncio.sleep(0.02)
            assert manager.public_status()["phase"] == "waiting_scan"
            assert scenario.login_page_requests == 1
        finally:
            await manager.close()

    asyncio.run(run())
