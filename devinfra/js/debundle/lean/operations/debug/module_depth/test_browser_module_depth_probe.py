"""Measure how deep an ES module import chain Chromium links and evaluates.

The graph is `chain_depth.mjs`'s: N modules in one import cycle, each importing
its predecessor first, entered at the last, so the DFS stack holds all N
(`lean/docs/import_cycles.md` § Depth). A measurement, not a gate: it records
each depth's outcome in `module_depth.json` among the undeclared outputs.
"""

# gazelle:include_dep //testing/frontend_visual:fixtures

import json
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Playwright, TimeoutError as PlaywrightTimeoutError
from starlette.applications import Starlette
from starlette.staticfiles import StaticFiles

from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.asgi import serve_app_in_loop
from testing.frontend_visual.context import deterministic_browser_context

pytest_plugins = ("testing.frontend_visual.fixtures",)
pytestmark = pytest.mark.asyncio(loop_scope="session")

DEPTHS = (500, 1_000, 2_000, 2_500, 3_000, 3_500, 4_000, 8_000)


def write_chain(directory: Path, n: int) -> None:
    """The graph `chain_depth.mjs N` writes, plus a page that loads it."""
    directory.mkdir()
    for i in range(n):
        target = (i + 1 + (i * 7) % max(n - 1, 1)) % n
        read = (i + 1) % n if target == i else target
        lines = [f'import "./m{i - 1}.mjs";'] if i > 0 else []
        if read != i:
            lines.append(f'import {{ f{read} }} from "./m{read}.mjs";')
        lines += [f"export function f{i}(d) {{ return d > 0 ? f{read}(d - 1) : {i}; }}", f"globalThis.order.push({i});"]
        (directory / f"m{i}.mjs").write_text("\n".join(lines) + "\n")
    (directory / "pre.mjs").write_text("globalThis.order = [];\n")
    (directory / "entry.mjs").write_text(
        f'import "./pre.mjs";\nimport "./m{n - 1}.mjs";\n'
        f"const o = globalThis.order;\n"
        f"globalThis.depthResult = {{ ordered: o.length === {n} && o.every((x, k) => x === k) }};\n"
    )
    # A link or evaluation error reaches the window's error event; a failed fetch the element's.
    (directory / "index.html").write_text(
        "<!doctype html>\n"
        '<script>addEventListener("error", (e) => { globalThis.depthError = String(e.message); });</script>\n'
        '<script type="module" src="entry.mjs" onerror="globalThis.depthError = \'load failed\'"></script>\n'
    )


async def load(playwright_driver: Playwright, directory: Path) -> dict[str, object]:
    app = Starlette()
    app.mount("/", StaticFiles(directory=directory))
    async with (
        serve_app_in_loop(app) as origin,
        deterministic_browser_context(
            playwright_driver, viewport={"width": 800, "height": 600}, frozen_now_ms=None
        ) as context,
    ):
        page = await context.new_page()
        assert context.browser is not None
        browser = context.browser.version
        await page.goto(f"{origin}/index.html", wait_until="commit")
        try:
            await page.wait_for_function(
                "globalThis.depthResult !== undefined || globalThis.depthError !== undefined",
                timeout=300_000,
                polling=500,
            )
        except PlaywrightTimeoutError as timeout:
            return {"loaded": False, "error": f"no result: {str(timeout).splitlines()[0]}"}
        result = await page.evaluate("globalThis.depthResult ?? null")
        if result is None:
            return {"loaded": False, "error": await page.evaluate("globalThis.depthError"), "browser": browser}
        return {"loaded": True, "ordered": result["ordered"], "browser": browser}


async def test_browser_module_depth_probe(playwright_driver: Playwright, tmp_path: Path) -> None:
    outcomes = {}
    for n in DEPTHS:
        write_chain(tmp_path / str(n), n)
        outcomes[n] = await load(playwright_driver, tmp_path / str(n))
        print(n, outcomes[n], flush=True)
    (undeclared_outputs_dir() / "module_depth.json").write_text(json.dumps(outcomes, indent=2))
    # The smallest depth is far below any limit, so the harness itself must work there.
    assert outcomes[DEPTHS[0]]["ordered"] is True


if __name__ == "__main__":
    pytest_bazel.main()
