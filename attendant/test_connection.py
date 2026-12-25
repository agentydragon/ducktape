"""Run the supervisor against synthetic application and sign-in origins in Chromium."""

import asyncio
from pathlib import Path

import pytest_bazel
from playwright.async_api import BrowserContext, Route, async_playwright
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from attendant.config import ConnectionConfig, Preferences
from attendant.connection import Connection
from testing.browser.launcher import CONTAINER_BASE_BROWSER_ARGS, chromium_executable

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


async def _exercise(context: BrowserContext, connection: Connection) -> None:
    await context.route("**/*", _serve)
    owner = await context.new_page()
    await owner.goto(_APP)
    await owner.evaluate("document.cookie='session=fixture'")
    await connection.bind(context)
    try:
        await _state(connection, "ready")
        page = connection.page
        assert page
        assert page != owner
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
        assert connection.page is page
        async with context.expect_page():
            await page.close()
        await _state(connection, "ready")
        assert connection.page != owner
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
        assert connection.page
        await connection.page.wait_for_function("window.started")
        await connection.control_provider("disable")
        assert await pending == {"error": "outcome_unknown"}
        assert await owner.evaluate("localStorage.getItem('retired')") == "yes"
        assert context.pages == [owner]
    finally:
        await connection.bind(None)


async def test_managed_document(tmp_path: Path) -> None:
    module = tmp_path / "cookie.js"
    module.write_text(_MODULE)
    config = ConnectionConfig.model_validate(
        {
            "profile": "primary",
            "url": _APP,
            "api_base": "https://shop.example/api/",
            "module": module,
            "timeout_seconds": 2,
        }
    )
    path = tmp_path / "state.json"
    connection = Connection("shop", config, Preferences(), path)
    async with (
        async_playwright() as playwright,
        await playwright.chromium.launch(
            executable_path=chromium_executable(), args=CONTAINER_BASE_BROWSER_ARGS
        ) as browser,
    ):
        await _exercise(await browser.new_context(), connection)
    restored = Connection("shop", config, Preferences.load(path), path)
    assert not restored.enabled
    assert restored.expected == "alice"


if __name__ == "__main__":
    pytest_bazel.main()
