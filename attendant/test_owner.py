"""Check owner login and the separation between public desktop and private callers."""

import asyncio
import sqlite3
import time
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager, closing
from pathlib import Path
from unittest.mock import AsyncMock, Mock

import pytest
import pytest_bazel
from playwright.sync_api import Route, sync_playwright
from starlette.applications import Starlette
from starlette.testclient import TestClient
from starlette.websockets import WebSocket, WebSocketDisconnect

from attendant.browser import Browser, Profile
from attendant.config import Config, DesktopTimeout, load_config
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
    (tmp_path / "shop.js").write_text("module.exports.default = async () => ({})")
    return load_config(path)


_COOKIE = "__Host-attendant_dashboard"
_MONTH = 30 * 24 * 60 * 60


def _dashboard(tmp_path: Path, **overrides: str) -> TestClient:
    config = owner_config(
        _ORIGIN, {**_ENV, "ATTENDANT_OWNER_SESSION_DB": str(tmp_path / "sessions.sqlite3"), **overrides}
    )
    (tmp_path / "main").mkdir(exist_ok=True)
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
    return TestClient(app, base_url=_ORIGIN, follow_redirects=False)


def test_dashboard_sessions(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    client = _dashboard(tmp_path)
    start = time.time()
    monkeypatch.setattr(time, "time", lambda: start)
    login = client.get("/auth/callback")
    assert login.status_code == 303
    assert f"Max-Age={_MONTH}" in login.headers["set-cookie"]
    prior = client.cookies[_COOKIE]
    assert client.get("/auth/callback").status_code == 303
    first = client.cookies[_COOKIE]
    assert prior != first
    # Different browsers have separate cookie jars.
    client.cookies.clear()
    assert client.get("/auth/callback").status_code == 303
    second = client.cookies[_COOKIE]
    assert first != second
    db_path = tmp_path / "sessions.sqlite3"
    assert first.encode() not in db_path.read_bytes()
    assert second.encode() not in db_path.read_bytes()
    assert db_path.stat().st_mode & 0o077 == 0

    # Rebuild the app after the original five-minute ID token has expired.
    monkeypatch.setattr(time, "time", lambda: start + 3600)
    restarted = _dashboard(tmp_path)
    restarted.cookies.set(_COOKIE, prior)
    assert restarted.get("/owner/profiles").status_code == 401
    restarted.cookies.set(_COOKIE, first)
    assert restarted.get("/owner/profiles").status_code == 200
    assert restarted.post("/auth/logout", headers=_HEADERS).status_code == 303
    again = _dashboard(tmp_path)
    again.cookies.set(_COOKIE, first)
    assert again.get("/owner/profiles").status_code == 401
    again.cookies.set(_COOKIE, second)
    assert again.get("/owner/profiles").status_code == 200
    # The lifetime is absolute, even if a browser continues to send its cookie.
    monkeypatch.setattr(time, "time", lambda: start + _MONTH)
    assert again.get("/owner/profiles").status_code == 401
    expired = _dashboard(tmp_path)
    expired.cookies.set(_COOKIE, second)
    assert expired.get("/owner/profiles").status_code == 401
    with closing(sqlite3.connect(db_path)) as db:
        assert db.execute("SELECT count(*) FROM sessions").fetchone() == (0,)


@pytest.mark.parametrize(
    ("setting", "value"),
    [
        ("ATTENDANT_ALLOWED_SUBJECT", "18"),
        ("ATTENDANT_ISSUER", "https://other.example.test/"),
        ("ATTENDANT_CLIENT_ID", "other"),
        ("ATTENDANT_SESSION_SECRET", "rotated"),
    ],
)
def test_owner_binding(tmp_path: Path, setting: str, value: str) -> None:
    original = _dashboard(tmp_path)
    assert original.get("/auth/callback").status_code == 303
    new = _dashboard(tmp_path, **{setting: value})
    new.cookies.update(original.cookies)
    assert new.get("/owner/profiles").status_code == 401


def test_dashboard(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    @asynccontextmanager
    async def no_browsers(app: Starlette) -> AsyncIterator[None]:
        yield

    async def desktop(client: WebSocket, display: str, keys: list[KeyRelay], limits: DesktopTimeout) -> None:
        await client.send_bytes(b"RFB 003.008\n")
        await asyncio.Event().wait()

    monkeypatch.setattr("attendant.service.serve_desktop", desktop)
    config = owner_config(_ORIGIN, {**_ENV, "ATTENDANT_OWNER_SESSION_DB": str(tmp_path / "sessions.sqlite3")})
    state = tmp_path / "state"
    (state / "main").mkdir(parents=True)
    profile = Profile("main", state / "main", Metrics())
    browser = Browser(state, {"main": profile}, Metrics())
    browser.display = ":1"
    monkeypatch.setattr("attendant.service.Browser", Mock(return_value=browser))
    profile.keys.connected.set()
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
        ticket = client.post("/owner/browser/desktop", headers=_HEADERS).json()["ticket"]
        url = "wss://attendant.example.test/owner/browser/desktop"
        with (
            pytest.raises(WebSocketDisconnect),
            client.websocket_connect(url, subprotocols=[ticket], headers={"Origin": "https://wrong.test"}),
        ):
            pytest.fail("Unexpected cross-origin connection")
        with client.websocket_connect(url, subprotocols=[ticket], headers=_HEADERS) as viewer:
            assert client.post("/owner/profiles/main/reset", headers=_HEADERS).status_code == 409
            assert viewer.receive_bytes() == b"RFB 003.008\n"
            other = TestClient(app, base_url=_ORIGIN, follow_redirects=False)
            assert other.get("/auth/callback").status_code == 303
            assert other.post("/auth/logout", headers=_HEADERS).status_code == 303
            assert client.get("/owner/browser").json()["viewing"]
            assert client.post("/auth/logout", headers=_HEADERS).headers["location"] == "/auth/signed-out"
            assert viewer.receive()["type"] == "websocket.close"
        assert client.get("/owner/profiles").status_code == 401


def test_owner_ui(tmp_path: Path) -> None:
    """Drive the bundled UI with Chromium's real Origin headers through the ASGI routes."""
    client = _dashboard(tmp_path)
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
        page.get_by_text("Starting Chrome", exact=True).wait_for()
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
