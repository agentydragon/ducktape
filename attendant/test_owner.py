"""Check owner login and the separation between public desktop and private callers."""

import asyncio
import time
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path
from unittest.mock import AsyncMock, Mock

import pytest
import pytest_bazel
from playwright.sync_api import Route, sync_playwright
from starlette.applications import Starlette
from starlette.testclient import TestClient
from starlette.websockets import WebSocket, WebSocketDisconnect

from attendant.browser import Profile
from attendant.config import Config, load_config
from attendant.metrics import Metrics
from attendant.owner import owner_config
from attendant.service import create_app
from attendant.webauthn.relay import KeyRelay
from testing.browser.launcher import CONTAINER_BASE_BROWSER_ARGS, chromium_executable

_ORIGIN = "https://attendant.example.test"
_HEADERS = {"Origin": _ORIGIN}
_ENV = {
    "ATTENDANT_ISSUER": "https://auth.example.test/",
    "ATTENDANT_CLIENT_ID": "attendant",
    "ATTENDANT_CLIENT_SECRET": "client-secret",
    "ATTENDANT_SESSION_SECRET": "session-secret",
    "ATTENDANT_ALLOWED_SUBJECT": "17",
}


def test_require_bound_owner() -> None:
    with pytest.raises(ValueError, match="owner-bound"):
        owner_config(_ORIGIN, {**_ENV, "ATTENDANT_ALLOWED_SUBJECT": ""})
    with pytest.raises(ValueError, match="HTTPS"):
        owner_config("http://example.test", _ENV.copy())


def _shop_config(tmp_path: Path) -> Config:
    path = tmp_path / "attendant.yaml"
    path.write_text("""\
profiles:
  main: {}
providers:
  site: {url: https://shop.test, api_base: https://shop.test, module: shop.js}
connections:
  shop: {profile: main, provider: site}
""")
    (tmp_path / "shop.js").write_text("export default async () => ({})")
    return load_config(path)


def test_dashboard(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    @asynccontextmanager
    async def no_browsers(app: Starlette) -> AsyncIterator[None]:
        yield

    async def desktop(client: WebSocket, display: str, keys: KeyRelay) -> None:
        await client.send_bytes(b"RFB 003.008\n")
        await asyncio.Event().wait()

    monkeypatch.setattr("attendant.service.serve_desktop", desktop)
    config = owner_config(_ORIGIN, _ENV.copy())
    state = tmp_path / "state"
    (state / "main").mkdir(parents=True)
    profile = Profile("main", state / "main", Metrics())
    profile.display = ":1"
    profile.browser = Mock()
    monkeypatch.setattr("attendant.service.Profile", Mock(return_value=profile))
    app = create_app(_shop_config(tmp_path), state, "o" * 32, sandbox=True, oidc=config)
    app.router.lifespan_context = no_browsers
    claims = {
        "iss": config.issuer,
        "aud": config.client_id,
        "sub": "18",
        "preferred_username": "owner",
        "exp": time.time() + 300,
    }
    app.state.oauth = Mock()
    app.state.oauth.create_client.return_value.authorize_access_token = AsyncMock(return_value={"userinfo": claims})
    with TestClient(app, base_url=_ORIGIN, follow_redirects=False) as client:
        assert client.get("/").headers["location"] == "/auth/login"
        assert client.get("/main.js").status_code == 401
        assert client.get("/owner/profiles").status_code == 401
        assert client.get("/auth/callback").status_code == 401
        assert client.get("/owner/connections").status_code == 401
        claims["sub"] = "17"
        assert client.get("/auth/callback").headers["location"] == "/"
        dashboard = client.get("/")
        assert dashboard.status_code == 200
        assert dashboard.headers["cache-control"] == "no-store"
        assert "shop" in dashboard.text
        assert "o" * 32 not in dashboard.text
        assert "main" in client.get("/owner/profiles").json()
        assert "shop" in client.get("/owner/connections").json()
        assert client.get("/profiles").status_code == 401
        assert client.get("/profiles", headers={"Authorization": "Bearer " + "o" * 32}).status_code == 200
        assert client.post("/connections/shop/evaluate", headers=_HEADERS).status_code == 401
        assert client.post("/owner/connections/shop/evaluate", headers=_HEADERS).status_code == 404
        assert client.post("/owner/profiles/main/pause").status_code == 403
        assert client.post("/owner/profiles/main/pause", headers={"Origin": "https://wrong.test"}).status_code == 403
        assert client.post("/owner/profiles/main/pause", headers=_HEADERS).status_code == 204
        assert client.post("/owner/connections/shop/disable", headers=_HEADERS).status_code == 204
        ticket = client.post("/owner/profiles/main/desktop", headers=_HEADERS).json()["ticket"]
        url = "wss://attendant.example.test/owner/profiles/main/desktop"
        with (
            pytest.raises(WebSocketDisconnect),
            client.websocket_connect(url, subprotocols=[ticket], headers={"Origin": "https://wrong.test"}),
        ):
            pytest.fail("Unexpected cross-origin connection")
        with client.websocket_connect(url, subprotocols=[ticket], headers=_HEADERS) as viewer:
            assert client.post("/owner/connections/shop/manual-login", headers=_HEADERS).status_code == 409
            assert viewer.receive_bytes() == b"RFB 003.008\n"
            assert client.post("/auth/logout", headers=_HEADERS).headers["location"] == "/auth/signed-out"
            assert viewer.receive()["type"] == "websocket.close"
        assert client.get("/owner/profiles").status_code == 401


def test_owner_ui(tmp_path: Path) -> None:
    """Drive the bundled UI with Chromium's real Origin headers through the ASGI routes."""
    config = owner_config(_ORIGIN, _ENV.copy())
    (tmp_path / "main").mkdir()
    app = create_app(_shop_config(tmp_path), tmp_path, "o" * 32, sandbox=True, oidc=config)
    claims = {
        "iss": config.issuer,
        "aud": config.client_id,
        "sub": config.allowed_subject,
        "preferred_username": "owner",
        "exp": time.time() + 300,
    }
    app.state.oauth = Mock()
    app.state.oauth.create_client.return_value.authorize_access_token = AsyncMock(return_value={"userinfo": claims})
    client = TestClient(app, base_url=_ORIGIN, follow_redirects=False)
    assert client.get("/auth/callback").status_code == 303

    offline = True
    compressed = []

    def serve(route: Route) -> None:
        request = route.request
        if offline and request.url.startswith(_ORIGIN + "/owner/"):
            route.fulfill(status=503)
            return
        headers = {k: v for k, v in request.headers.items() if k in ("origin", "sec-fetch-site")}
        # Playwright only intercepts the first request of a redirect chain.
        response = client.request(request.method, request.url, headers=headers, follow_redirects=True)
        if request.url.startswith(_ORIGIN + "/chunks/") and len(response.content) > 10000:
            assert "private" in response.headers["cache-control"]
            assert response.headers["content-encoding"] == "gzip"
            compressed.append(request.url)
        # TestClient has already decoded compressed responses.
        sent = {k: v for k, v in response.headers.items() if k not in ("content-encoding", "content-length")}
        route.fulfill(status=response.status_code, headers=sent, body=response.content)

    with (
        sync_playwright() as playwright,
        playwright.chromium.launch(executable_path=chromium_executable(), args=CONTAINER_BASE_BROWSER_ARGS) as browser,
    ):
        page = browser.new_page()
        page.set_default_timeout(6000)
        page.route(_ORIGIN + "/**", serve)
        page.goto(_ORIGIN)
        page.get_by_text("shop", exact=True).wait_for()
        page.get_by_role("button", name="Open desktop").wait_for()
        page.get_by_role("button", name="Sign in", exact=True).wait_for()
        page.get_by_text("Attendant disconnected", exact=True).wait_for()
        page.get_by_text("No external debugger", exact=True).wait_for()
        for label in ("New window", "Open login page", "Focus tab"):
            assert page.get_by_role("button", name=label).count() == 0
        assert compressed
        page.get_by_text("Could not refresh browser status", exact=False).wait_for()
        offline = False
        page.get_by_text("Could not refresh browser status", exact=False).wait_for(state="hidden")
        page.get_by_role("button", name="Pause requests").click()
        page.get_by_role("button", name="Resume requests").wait_for()
        assert page.locator('input[name="token"]').count() == 0
        page.get_by_role("button", name="Sign out").click()
        page.wait_for_load_state()
        assert "You are signed out of Attendant." in page.locator("body").inner_text()
        assert client.get("/owner/profiles").status_code == 401


if __name__ == "__main__":
    pytest_bazel.main()
