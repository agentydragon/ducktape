"""Check in a browser that every page has the globals that `builtins: [window]` promises."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import json
import os
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Playwright
from python.runfiles import Runfiles
from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import HTMLResponse
from starlette.routing import Route

from testing.asgi import serve_app_in_loop
from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")


async def blank(_: Request) -> HTMLResponse:
    return HTMLResponse("<!doctype html>")


@pytest.fixture
def table(runfiles: Runfiles) -> dict[str, list[str]]:
    path = runfiles.Rlocation(os.environ["STANDARD_WINDOW"])
    assert path is not None
    names: dict[str, list[str]] = json.loads(Path(path).read_text())
    return names


async def test_page_has_the_standard_globals(playwright_driver: Playwright, table: dict[str, list[str]]) -> None:
    assert "HTMLElement" in table["functions"]
    async with (
        serve_app_in_loop(Starlette(routes=[Route("/", blank)])) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        await page.goto(origin)
        # The checker also takes different names for different objects.
        wrong = await page.evaluate(
            """({functions, objects}) => {
              const names = new Map();
              return [...functions.map(n => [n, "function"]), ...objects.map(n => [n, "object"])].filter(([n, type]) => {
                const value = globalThis[n], repeated = names.has(value);
                names.set(value, n);
                return typeof value !== type || value === null || repeated;
              });
            }""",
            table,
        )
    assert wrong == []


if __name__ == "__main__":
    pytest_bazel.main()
