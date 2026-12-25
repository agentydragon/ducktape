"""Run the supervisor against synthetic application and sign-in origins in Chromium."""

import asyncio
from contextlib import suppress
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest_bazel
from playwright.async_api import BrowserContext, Route, async_playwright
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from attendant.browser import Profile
from attendant.cdp import Browser
from attendant.config import ConnectionConfig, Preferences, ProviderConfig
from attendant.connection import Connection
from attendant.metrics import Metrics
from testing.browser.launcher import CONTAINER_BASE_BROWSER_ARGS, chromium_executable
from testing.threaded_http import serve_http_in_thread

_APP = "https://shop.example/app"
_LOGIN = "https://login.example/login"
_MODULE = """
export default async function install({signal}) {
  window.installs = (window.installs || 0) + 1;
  signal.addEventListener("abort", () => localStorage.setItem("retired", "yes"));
  return {
    async *observeSession() {
      yield {state:"ready", accountId:localStorage.getItem("account") || "alice"};
      await new Promise(resolve => signal.addEventListener("abort", resolve));
    }
  };
}
"""


@retry(stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError), reraise=True)
async def _state(connection: Connection, state: str) -> None:
    assert connection.state == state


async def _serve(route: Route) -> None:
    if route.request.url.endswith("/api/me"):
        await route.fulfill(body=await route.request.header_value("cookie") or "none")
    else:
        await route.fulfill(content_type="text/html", body="<title>Fixture</title>")


async def _exercise(context: BrowserContext, browser: Browser, connection: Connection) -> None:
    await context.route("**/*", _serve)
    owner = context.pages[0]
    await owner.goto(_APP)
    await owner.evaluate("document.cookie='session=fixture'")
    await connection.bind(browser)
    try:
        await _state(connection, "ready")
        (page,) = [p for p in context.pages if p != owner]
        assert await connection.evaluate("async path => (await attendant.fetch(path)).text()", "me") == {
            "json": '"session=fixture"'
        }
        # Request cancellation stays local to that fetch. Its sibling and
        # subsequent evaluations still use the original installation.
        cancelled = await connection.evaluate(
            """async () => {
              const controller = new AbortController();
              controller.abort();
              try { await attendant.fetch("me", {signal:controller.signal}); }
              catch (e) { return [e.name, (await attendant.fetch("me")).status]; }
            }""",
            None,
        )
        assert cancelled == {"json": '["AbortError",200]'}
        assert await connection.evaluate("() => 'x'.repeat(5*1024*1024)", None) == {"error": "result_too_large"}
        await page.evaluate("history.pushState({}, '', '/next')")
        assert await connection.evaluate("() => window.installs", None) == {"json": "1"}
        await page.goto(_LOGIN)
        await _state(connection, "sign_in_needed")
        assert await page.evaluate("typeof window.installs") == "undefined"
        assert len(context.pages) == 2
        assert await connection.evaluate("() => 1", None) == {"error": "not_ready"}
        await owner.evaluate("localStorage.setItem('account','bob')")
        await page.goto(_APP)
        await _state(connection, "account_mismatch")
        assert connection.expected == "alice"
        assert await connection.evaluate("() => 1", None) == {"error": "not_ready"}
        await owner.evaluate("localStorage.removeItem('account')")
        await page.reload()
        await _state(connection, "ready")
        assert page in context.pages
        assert await page.evaluate("window.installs") == 1
        async with context.expect_page():
            await page.close()
        await _state(connection, "ready")
        assert owner in context.pages
        timed_out = await connection.evaluate(
            """async () => {
               localStorage.setItem("count", String(Number(localStorage.getItem("count")) + 1));
               await new Promise(() => {});
            }""",
            None,
        )
        assert timed_out == {"error": "outcome_unknown"}
        await _state(connection, "ready")
        assert await owner.evaluate("localStorage.getItem('count')") == "1"
        await owner.evaluate("localStorage.removeItem('retired')")
        pending = asyncio.create_task(
            connection.evaluate("async () => { window.started = true; await new Promise(() => {}); }", None)
        )
        (current,) = [p for p in context.pages if p != owner]
        await current.wait_for_function("window.started")
        await connection.control_provider("disable")
        assert await pending == {"error": "outcome_unknown"}
        assert await owner.evaluate("localStorage.getItem('retired')") == "yes"
        assert context.pages == [owner]
    finally:
        await connection.bind(None)


async def test_managed_document(tmp_path: Path) -> None:
    module = tmp_path / "cookie.js"
    module.write_text(_MODULE)
    config = ConnectionConfig(profile="primary", provider="site", timeout_seconds=2)
    provider = ProviderConfig.model_validate({"url": _APP, "api_base": "https://shop.example/api/", "module": module})
    path = tmp_path / "state.json"
    connection = Connection("shop", config, provider, Preferences(), path)
    async with (
        async_playwright() as playwright,
        await playwright.chromium.launch_persistent_context(
            tmp_path / "chrome",
            executable_path=chromium_executable(),
            args=[*CONTAINER_BASE_BROWSER_ARGS, "--remote-debugging-port=0"],
        ) as context,
    ):
        port, endpoint = (tmp_path / "chrome" / "DevToolsActivePort").read_text().splitlines()
        async with Browser.connect(f"ws://127.0.0.1:{port}{endpoint}") as browser:
            await _exercise(context, browser, connection)
    restored = Connection("shop", config, provider, Preferences.load(path), path)
    assert not restored.enabled
    assert restored.expected == "alice"


async def test_reconnect_to_existing_browser(tmp_path: Path) -> None:
    """Lose the internal CDP client during an owner visit to the same URL as a managed page."""
    (tmp_path / "index.html").write_text("<title>Shop</title>")
    module = tmp_path / "provider.js"
    module.write_text(_MODULE)
    directory = tmp_path / "profile"
    profile = Profile("main", directory, Metrics())
    server = ThreadingHTTPServer(("127.0.0.1", 0), partial(SimpleHTTPRequestHandler, directory=str(tmp_path)))
    with serve_http_in_thread(server):
        url = f"http://127.0.0.1:{server.server_port}/"
        config = ConnectionConfig(profile="main", provider="site")
        provider = ProviderConfig.model_validate({"url": url, "api_base": url, "module": module})
        shop = Connection("shop", config, provider, profile.preferences, profile.preference_path)
        profile.connections["shop"] = shop
        async with (
            async_playwright() as playwright,
            await playwright.chromium.launch_persistent_context(
                directory,
                executable_path=chromium_executable(),
                args=[*CONTAINER_BASE_BROWSER_ARGS, "--remote-debugging-port=0"],
            ) as context,
        ):
            owner = await context.new_page()
            await owner.goto(url)
            await owner.evaluate("window.inProgress = true")
            port, path = (directory / "DevToolsActivePort").read_text().splitlines()
            task = asyncio.create_task(profile._manage(f"ws://127.0.0.1:{port}{path}"))
            try:
                await _state(shop, "ready")
                first = profile.browser
                assert first is not None
                assert len(first.tabs) == 1
                assert next(iter(first.tabs.values())) is shop.page
                async with owner.expect_popup() as popup:
                    await owner.evaluate("url => { window.open(url); }", url)
                child = await popup.value
                await child.wait_for_load_state()
                assert await child.evaluate("typeof window.installs") == "undefined"
                assert len(first.tabs) == 1
                call = asyncio.create_task(
                    shop.evaluate(
                        """async () => {
                        localStorage.setItem("calls", String(Number(localStorage.getItem("calls")) + 1));
                        await new Promise(() => {});
                    }""",
                        None,
                    )
                )
                await owner.wait_for_function("localStorage.getItem('calls') === '1'")
                async with context.expect_page(timeout=10000):
                    await first.socket.close()
                assert await call == {"error": "outcome_unknown"}
                assert profile.browser is not first
                await _state(shop, "ready")
                assert await owner.evaluate("window.inProgress")
                assert await owner.evaluate("localStorage.getItem('calls')") == "1"
                assert not child.is_closed()
                assert len([p for p in context.pages if p.url == url]) == 3
            finally:
                task.cancel()
                with suppress(asyncio.CancelledError):
                    await task


if __name__ == "__main__":
    pytest_bazel.main()
