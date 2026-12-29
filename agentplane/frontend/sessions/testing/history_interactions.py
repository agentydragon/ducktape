"""Session history position assertions for browser integration tests."""

import json
from pathlib import Path
from typing import cast
from urllib.parse import urlsplit

from playwright.async_api import Locator, Page, TimeoutError as PlaywrightTimeoutError
from python.runfiles import Runfiles

from agentplane.app.testing import session_view_marks
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


def session_page_script() -> Path:
    """`window.__sessionPage`, the page-side half of the reading-anchor and gesture helpers."""
    return Runfiles.CreateOrRaise().root() / "ducktape/agentplane/frontend/sessions/testing/session_page.js"


async def frames(page: Page) -> None:
    """Wait for the paint after the next layout and its effects or observers."""
    await page.evaluate("() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))")


async def expect_projected_cursor(page: Page, cursor: int) -> None:
    await page.wait_for_function(
        """cursor => {
            const value = document.querySelector('[data-projection-cursor]')?.dataset.projectionCursor;
            return value !== undefined && BigInt(value) >= BigInt(cursor);
        }""",
        arg=str(cursor),
    )


async def capture_reading_anchor(area: Locator) -> dict[str, str | float]:
    """The first row whose bottom is below the viewport top, and its position -- the reader's
    place, sampled once two consecutive frames agree so a pending re-measure right after a
    just-ended gesture cannot register as a false position."""
    return cast("dict[str, str | float]", await area.evaluate("area => window.__sessionPage.settledAnchor(area)"))


async def expect_reading_anchor(page: Page, anchor: dict[str, str | float]) -> None:
    try:
        await page.wait_for_function(
            """anchor => {
            const area = document.querySelector('[aria-label="Session history"]');
            const item = area.querySelector(`[data-session-anchor="${anchor.cursor}"]`);
            return item !== null && Math.abs(
                item.getBoundingClientRect().top - area.getBoundingClientRect().top - anchor.offset
            ) <= 2;
        }""",
            arg=anchor,
        )
    except PlaywrightTimeoutError:
        geometry = await page.evaluate(
            """expected => {
                const area = document.querySelector('[aria-label="Session history"]');
                const top = area.getBoundingClientRect().top;
                return {
                    expected,
                    scrollTop: area.scrollTop,
                    scrollHeight: area.scrollHeight,
                    viewportHeight: area.clientHeight,
                    viewportWidth: area.clientWidth,
                    rows: [...area.querySelectorAll('[data-session-anchor]')].map(item => ({
                        cursor: item.dataset.sessionAnchor,
                        offset: item.getBoundingClientRect().top - top,
                        height: item.getBoundingClientRect().height,
                    })),
                };
            }""",
            anchor,
        )
        session_id = urlsplit(page.url).fragment.split("/")[-1]
        (undeclared_outputs_dir() / f"reading-anchor-{session_id}.json").write_text(json.dumps(geometry, indent=2))
        raise


async def expect_history_bottom(page: Page) -> None:
    try:
        await page.wait_for_function(
            """() => {
                const area = document.querySelector('[aria-label="Session history"]');
                return area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
            }"""
        )
    except PlaywrightTimeoutError:
        raise AssertionError(
            f"the history never reached its bottom; its last events:\n{await session_view_marks.recent(page, 60)}"
        ) from None
