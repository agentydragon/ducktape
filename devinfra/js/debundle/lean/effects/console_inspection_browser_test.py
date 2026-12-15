"""Contrast Node's custom inspection protocol with Chromium's native console."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import pytest
import pytest_bazel
from playwright.async_api import Playwright

from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)


@pytest.mark.asyncio(loop_scope="session")
async def test_chromium_console_does_not_invoke_node_inspector(playwright_driver: Playwright) -> None:
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        observed = await page.evaluate("""() => {
            let hits = 0;
            const key = Symbol.for("nodejs.util.inspect.custom");
            const obj = { [key]() { hits++; return "hook"; } };
            console.log({ nested: obj });
            const afterLog = hits;
            obj[key]();
            return [afterLog, hits];
        }""")
        assert observed == [0, 1]


if __name__ == "__main__":
    pytest_bazel.main()
