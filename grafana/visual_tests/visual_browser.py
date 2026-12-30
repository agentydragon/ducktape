"""Capture a Grafana dashboard in kiosk mode, with optional synthetic Prometheus data."""

import json
import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path

from playwright.async_api import Response, async_playwright, expect
from python.runfiles import Runfiles

from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_harness import grafana_dashboard, record_stage
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.context import FROZEN_NOW_MS, deterministic_browser_context
from testing.frontend_visual.page_capture import WAIT_TIMEOUT_MS

# Grafana mounts a panel once an IntersectionObserver reports it near the viewport. Until then its grid item
# holds a single non-breaking space.
_PANELS_MOUNTED_JS = """() => Array.from(document.querySelectorAll(".react-grid-item"))
    .every(item => item.textContent.trim() !== "")"""
# A panel with a legend draws its plot only after measuring the legend, later than its query.
_PLOTS_DRAWN_JS = """() => Array.from(document.querySelectorAll('[data-testid="data-testid panel content"]'))
    .filter(panel => panel.querySelector('[data-testid^="data-testid VizLegend series"]'))
    .every(panel => panel.querySelector("canvas, svg"))"""


@asynccontextmanager
async def prometheus_dashboard(
    tmp_path: Path, outputs: BoundTestOutputs, *, title: str, samples: str, start: int, end: int
) -> AsyncIterator[tuple[VisualPage, str]]:
    """Yield the overview and its kiosk URL. Check datasource responses after capture."""
    # A scenario's first assertion waits for Grafana to boot, which exceeds the 5 s default on a busy executor.
    expect.set_options(timeout=WAIT_TIMEOUT_MS)
    dashboard = json.loads((Runfiles.CreateOrRaise().root() / os.environ["GRAFANA_DASHBOARD_RLOCATION"]).read_text())
    with grafana_dashboard(dashboard, prometheus_samples=(tmp_path, samples)) as base_url:
        async with (
            async_playwright() as playwright,
            deterministic_browser_context(
                playwright, viewport={"width": 1440, "height": 900}, frozen_now_ms=FROZEN_NOW_MS, color_scheme="dark"
            ) as context,
        ):
            page = await context.new_page()
            with VisualPage(page, outputs=outputs, title=title) as view:
                queries: list[Response] = []

                def collect(response: Response) -> None:
                    if "/api/ds/query" in response.url:
                        queries.append(response)

                page.on("response", collect)
                record_stage(f"loading {title}")
                url = (
                    f"{base_url}/d/{dashboard['uid']}/dashboard?orgId=1&kiosk=1&render=1&fullPageImage=true"
                    f"&from={start * 1000}&to={end * 1000}"
                )
                yield view, url
                page.remove_listener("response", collect)
                assert queries, "Grafana issued no datasource queries"
                errors: list[str] = []
                for response in queries:
                    if response.status >= 400:
                        errors.append(f"datasource HTTP {response.status}: {response.url}")
                    else:
                        body = await response.json()
                        errors.extend(
                            str(result["error"]) for result in body.get("results", {}).values() if result.get("error")
                        )
                assert not errors, errors


async def capture_dashboard(view: VisualPage, *, checkpoint: str = "dashboard") -> None:
    """Warm lazy panels, wait for Grafana queries, then capture the full page.

    Grafana Image Renderer scrolls the page to activate lazy content, waits for
    the Scenes query counter and network, then resizes to the full page height.
    """
    page = view.page
    refresh = page.get_by_role("button", name="Refresh", exact=True)

    async def wait_for_panels() -> None:
        # The Scenes counter can be zero while Grafana is still expanding
        # repeated rows. Wait for the toolbar to leave its Cancel state too.
        await page.wait_for_function(
            "!window.__grafanaSceneContext || !(window.__grafanaRunningQueryCount > 0)", timeout=30000
        )
        await expect(refresh).to_be_visible(timeout=30000)
        await page.wait_for_function(_PLOTS_DRAWN_JS, timeout=30000)

    await wait_for_panels()
    await page.evaluate(
        """async () => {
            const scrolls = Math.floor(document.body.scrollHeight / window.innerHeight);
            for (let i = 0; i < scrolls; i++) {
                window.scrollBy(0, window.innerHeight);
                await new Promise(resolve => setTimeout(resolve, 50));
            }
            window.scrollTo(0, 0);
        }"""
    )
    await wait_for_panels()
    await view.check(context="dashboard after scrolling")
    for _ in range(5):
        height = await page.evaluate("document.body.scrollHeight")
        if height > 16000:
            raise AssertionError(f"dashboard height {height}px exceeds the supported screenshot size")
        viewport = page.viewport_size
        assert viewport is not None
        if height <= viewport["height"]:
            break
        await page.set_viewport_size({"width": viewport["width"], "height": height})
        await page.evaluate("() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))")
        await page.wait_for_function(_PANELS_MOUNTED_JS, timeout=30000)
        await wait_for_panels()
        await view.check(context="dashboard after resize")
    else:
        raise AssertionError("dashboard height did not stabilize")
    await view.capture(checkpoint, full_page=True, animations="disabled")
    assert await refresh.is_visible(), "Grafana started loading during capture"
