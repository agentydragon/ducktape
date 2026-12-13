"""Observe native Window console previews and retained arguments separately."""

# gazelle:include_dep //testing/frontend_visual:fixtures

import json
import os
import subprocess
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel
from playwright.async_api import BrowserContext, ConsoleMessage, Page, Playwright, Route
from python.runfiles import Runfiles

from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")


def listen(page: Page) -> list[ConsoleMessage]:
    messages: list[ConsoleMessage] = []

    def record(message: ConsoleMessage) -> None:
        messages.append(message)

    page.on("console", record)
    return messages


@pytest.mark.parametrize(("literal", "key"), [("{n: 1}", "n"), ("[1]", "0")])
async def test_retained_arguments(playwright_driver: Playwright, literal: str, key: str) -> None:
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        messages = listen(page)
        cdp = await context.new_cdp_session(page)
        events: list[dict[str, Any]] = []

        def capture(event: dict[str, Any]) -> None:
            events.append(event)

        cdp.on("Runtime.consoleAPICalled", capture)
        await cdp.send("Runtime.enable")
        await page.evaluate(
            f"""() => {{
                const x = {literal}, y = {literal};
                console.log(x, x, y);
                console.log(x, y, y);
                x["{key}"] = 2;
                console.log(x, y, y);
                x["{key}"] = 3;
            }}"""
        )
        # Equal previews and first-handoff order [x, y] lose the middle argument.
        # Conversely, equal handles and final heap lose the value at call time.
        previews = [
            [next(p["value"] for p in arg["preview"]["properties"] if p["name"] == key) for arg in event["args"]]
            for event in events
        ]
        assert previews == [["1", "1", "1"], ["1", "1", "1"], ["2", "1", "1"]]
        assert await page.evaluate(
            """rows => {
                const [x, , y] = rows[0];
                return rows.map(row => row.map(v => v === x ? "x" : v === y ? "y" : "?"));
            }""",
            [message.args for message in messages],
        ) == [["x", "x", "y"], ["x", "y", "y"], ["x", "y", "y"]]
        assert await page.evaluate(
            "([rows, key]) => rows.map(row => row.map(v => v[key]))", [[m.args for m in messages], key]
        ) == [[3, 3, 1], [3, 1, 1], [3, 1, 1]]


async def test_argument_effects(playwright_driver: Playwright) -> None:
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
    ) as context:
        page = await context.new_page()
        messages = listen(page)
        assert await page.evaluate(
            """() => {
                let i = 0;
                const child = { n: 0 };
                const parent = {
                    pair: [child, child],
                    get extra() { ++i; throw new Error("getter"); },
                    toString() { ++i; throw new Error("coercion"); }
                };
                const result = console.log(++i, parent, ++i);
                child.n = 7;
                try { console.log(++i, parent.extra, ++i); }
                catch (error) { return [result === undefined, error.message, i]; }
            }"""
        ) == [True, "getter", 4]
        # The throwing argument aborted the second call. Only the retained
        # parent gives the inspector access to either path to the child.
        (message,) = messages
        observed = await page.evaluate("([a, {pair}, b]) => [a, pair[0] === pair[1], pair[1].n, b]", message.args)
        assert observed == [1, True, 7, 2]
        assert await page.evaluate(
            """() => {
                const x = { n: 1 };
                console.log = value => { value.n++; throw new RangeError(); };
                try { console.log(x); } catch (error) { return [error.name, x.n]; }
            }"""
        ) == ["RangeError", 2]
        assert len(messages) == 1


async def observe(context: BrowserContext, directory: Path) -> list[Any]:
    async def serve(route: Route) -> None:
        path = route.request.url.removeprefix("http://localhost")
        if path == "/":
            await route.fulfill(content_type="text/html", body="<!doctype html>")
        elif path in ("/entry.mjs", "/moved.mjs"):
            await route.fulfill(content_type="text/javascript", path=directory / path[1:])
        else:
            await route.abort()

    page = await context.new_page()
    await page.route("**/*", serve)
    await page.goto("http://localhost/")
    messages = listen(page)
    await page.evaluate("import('./entry.mjs').then(() => true)")
    assert [m.type for m in messages] == ["log"]
    # Only these eight flat, data-only fixtures; identity is checked separately.
    args = [await handle.json_value() for handle in messages[0].args]
    await page.close()
    return args


@pytest.fixture
def declarations(runfiles: Runfiles, tmp_path: Path) -> list[dict[str, str]]:
    runner = runfiles.Rlocation(os.environ["RETAINED_DECLARATIONS"])
    assert runner
    manifest = tmp_path / "cases.jsonl"
    subprocess.run([runner], check=True, env={**os.environ, "RETAINED_CONSOLE_CASES": str(manifest)})
    return [json.loads(line) for line in manifest.read_text().splitlines()]


async def test_retained_declarations(playwright_driver: Playwright, declarations: list[dict[str, str]]) -> None:
    assert len(declarations) == 8
    async with deterministic_browser_context(
        playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
    ) as context:
        originals = []
        for case in declarations:
            original = await observe(context, Path(case["entry"]).parent)
            assert await observe(context, Path(case["out"])) == original
            originals.append(original)
        assert originals.count([[2, 2]]) == 4
        assert originals.count([{"x": 2, "y": "2"}]) == 2
        assert [["new 1", "new 2"], 1, 2] in originals
        assert [["note 1", "new 2"], 1, 2] in originals


if __name__ == "__main__":
    pytest_bazel.main()
