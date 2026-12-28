"""Real Chromium gestures and position assertions shared by fixture and integration histories."""

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path
from typing import cast
from urllib.parse import urlsplit

from playwright.async_api import Locator, Page, TimeoutError as PlaywrightTimeoutError, expect
from python.runfiles import Runfiles

from agentplane.app.testing import session_view_marks
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


def session_page_script() -> Path:
    """`window.__sessionPage`, the page-side half of the reading-anchor and gesture helpers."""
    return Runfiles.CreateOrRaise().root() / "ducktape/agentplane/frontend/sessions/testing/session_page.js"


async def install_history_recorders(page: Page) -> None:
    """Load `window.__sessionPage` and the session-view mark recorder into a page whose app is not
    mounted yet, as the integration browser tests install them before each page loads."""
    await page.add_script_tag(path=session_view_marks.script_path())
    await page.add_script_tag(path=session_page_script())


async def frames(page: Page) -> None:
    """Wait for the paint after the next layout and its effects or observers."""
    await page.evaluate("() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))")


async def wheel(page: Page, delta: float) -> None:
    """One wheel gesture over the history, until it has ended and the app has adopted where it left
    the reader."""
    history = page.get_by_role("region", name="Session history", exact=True)
    await history.hover()
    gesture = await history.evaluate_handle("""area => ({
        ended: new Promise(resolve => area.addEventListener("scrollend", resolve, { once: true }))
    })""")
    await page.mouse.wheel(0, round(delta))
    async with asyncio.timeout(30):
        await gesture.evaluate("gesture => gesture.ended")
    await gesture.dispose()


async def read_at(page: Page, target: Locator, fraction: float) -> None:
    """Wheels the history as a reader does until `target` sits `fraction` of the way down it, or the
    history ends, and the gesture has ended, so the app has adopted the place it left the reader at."""
    for _ in range(40):
        # One evaluation, without Locator.evaluate's wait: the virtualizer can unmount the row between
        # looking for it and measuring it.
        distance = await target.evaluate_all(
            """(elements, fraction) => {
                const [element] = elements;
                if (!element) return null;
                const area = element.closest('[aria-label="Session history"]');
                const bounds = area.getBoundingClientRect();
                const wanted = element.getBoundingClientRect().top - bounds.top - fraction * bounds.height;
                return Math.min(wanted, area.scrollHeight - area.clientHeight - area.scrollTop);
            }""",
            fraction,
        )
        if distance is None:
            distance = -400  # Not mounted: it is further up than the rows that are.
        if abs(distance) <= 20:
            await frames(page)
            return
        await wheel(page, distance)
    raise AssertionError(f"scrolling never brought {target} to {fraction} of the way down the history")


@asynccontextmanager
async def holding_still(page: Page, line: Locator, *, rest_first: bool = True) -> AsyncIterator[None]:
    """Fails unless `line` stays where it is on screen, in every frame painted from here until the
    block's layout has settled: the reader's place is what they just clicked, and the history's
    scrolling may not carry it away. "Where it is" is where it is once the history says its layout
    has come to rest (`data-layout-settled`): it keeps measuring rows, and moving the ones it has
    laid out, for a while after it loads, and that shift is not the click's. `rest_first=False` for
    a layout that keeps changing by design, such as output streaming in below the line."""
    try:
        async with asyncio.timeout(30):
            watch = await line.evaluate_handle(
                """(element, restFirst) => new Promise(resolve => {
                    const area = document.querySelector('[aria-label="Session history"]');
                    const state = { drift: 0, detached: false, stopped: false };
                    const sample = start => {
                        if (state.stopped) return;
                        if (element.isConnected) {
                            state.drift = Math.max(state.drift, Math.abs(element.getBoundingClientRect().top - start));
                        } else state.detached = true;
                        requestAnimationFrame(() => sample(start));
                    };
                    const begin = () => requestAnimationFrame(() => {
                        if (restFirst && area.dataset.layoutSettled !== "true") return begin();
                        sample(element.getBoundingClientRect().top);
                        resolve(state);
                    });
                    begin();
                })""",
                rest_first,
            )
    except TimeoutError:
        raise AssertionError(
            f"{line} never came to rest; the history's last events:\n{await session_view_marks.recent(page, 40)}"
        ) from None
    try:
        yield
        await frames(page)
        outcome = await watch.evaluate(
            "state => { state.stopped = true; return { drift: state.drift, detached: state.detached }; }"
        )
    finally:
        await watch.dispose()
    assert not outcome["detached"], (
        f"{line} left the page; the history's last events:\n{await session_view_marks.recent(page, 60)}"
    )
    assert outcome["drift"] <= 2, (
        f"{line} moved {outcome['drift']}px from where it was clicked; the history's last events:\n"
        f"{await session_view_marks.recent(page, 60)}"
    )


def tool_call_in(run: Locator, name: str) -> tuple[Locator, Locator]:
    """A call in `run` and the card around it, whose top edge holds still as the call opens."""
    selector = ".transcript-step-details"
    call = run.locator(selector, has_text=f"Run tool {name}")
    card = call.locator(
        "xpath=ancestor::*[contains(concat(' ', normalize-space(@class), ' '), ' transcript-inspection-owner ')][1]"
    )
    return call, card


async def scroll_into_tool_output(page: Page, call: Locator, show_all: Locator) -> tuple[Locator, Locator]:
    """Expand the 60-line fixture and read deep enough to exercise the sticky collapse control."""
    await show_all.click()
    collapse = call.locator(".agentplane-output-disclosure .ui-disclosure-summary")
    output_line = call.locator('.ui-clamped-block[data-label="Output"] .cm-line').filter(has_text="output line 45")
    await wheel(page, 500)
    await expect(output_line).to_be_visible()
    await read_at(page, output_line, 0.5)
    await expect(collapse).to_be_in_viewport()
    return collapse, output_line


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


async def wheel_and_capture_anchor_at_scrollend(page: Page, area: Locator, delta_y: float) -> dict[str, str | float]:
    """Wheel `area` and return the reader's place as the gesture's scrollend event sees it -- the
    instant the app adopts it. capture_reading_anchor samples frames later, which is too late when
    older pages land right after the scrollend: it can catch the position part-way through the
    scroll restorations they trigger, not the one the reader left."""
    gesture = await area.evaluate_handle("area => window.__sessionPage.anchorAtScrollend(area)")
    await page.mouse.wheel(0, delta_y)
    async with asyncio.timeout(30):
        anchor = cast("dict[str, str | float]", await gesture.evaluate("gesture => gesture.anchor"))
    await gesture.dispose()
    return anchor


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
