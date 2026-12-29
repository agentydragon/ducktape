"""How the history follows and paginates a running session.

The fixture app's `LiveSession` hands the session view each protocol event's fold rows as one commit.
Pagination uses the production window over stored fixture events. Real History reads and reconnects
stay in `agentplane/app/browser/`.
"""

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import replace

import pytest
import pytest_asyncio
import pytest_bazel
from playwright.async_api import Locator, Page, TimeoutError as PlaywrightTimeoutError, expect

from agentplane.app.testing import session_view_marks
from agentplane.frontend.sessions.testing.history_interactions import (
    capture_reading_anchor,
    expect_history_bottom,
    expect_projected_cursor,
    expect_reading_anchor,
    frames,
    holding_still,
    install_history_recorders,
    read_at,
    scroll_into_tool_output,
    tool_call_in,
    wheel,
    wheel_and_capture_anchor_at_scrollend,
)
from agentplane.frontend.testing.app import RUNNING_SESSION, AgentplaneFixture, Flag, LiveSession
from agentplane.proto import event_pb2
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import DESKTOP, MOBILE, MOBILE_TOUCH, SMALL_MOBILE, Viewport

pytestmark = pytest.mark.asyncio(loop_scope="session")

ASSISTANT_TEXT = event_pb2.ITEM_KIND_ASSISTANT_TEXT
DESKTOP_AND_PHONE = pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "phone"])


@pytest_asyncio.fixture(loop_scope="session")
async def live(view: VisualPage, app: AgentplaneFixture) -> LiveSession:
    """The running session, mounted once its first message is in."""
    session = await app.live_session()
    await session.message("retained-prefix", "Test retained prefix")
    await install_history_recorders(view.page)
    await app.mount_session(RUNNING_SESSION)
    await expect(view.page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    return session


def history_of(page: Page) -> Locator:
    return page.get_by_role("region", name="Session history", exact=True)


async def append_messages(live: LiveSession, prefix: str, numbers: range) -> int:
    """One finished assistant message per number, of varying height; the cursor of the last."""
    cursor = 0
    for number in numbers:
        text = f"Window message {number:03d}: " + "measured variable-height text " * (number % 4 + 1)
        cursor = await live.message(f"{prefix}-{number:03d}", text)
    return cursor


async def append_tool_call(live: LiveSession, name: str) -> int:
    """A finished `Bash` call whose command and output are each taller than their clamps."""
    item_id = f"resize-tool-{name}"
    await live.item_started(item_id, event_pb2.ITEM_KIND_TOOL_CALL, "Bash")
    arguments = {
        "command": "\n".join(f"echo command line {number}" for number in range(24)),
        "description": f"Run tool {name}",
    }
    await live.tool_arguments(item_id, json.dumps(arguments))
    output = "\n".join(f"output line {number}" for number in range(60))
    return await live.tool_completed(item_id, output, succeeded=True)


async def append_run_among_rows(page: Page, live: LiveSession, *, below: int) -> None:
    """Reading rows, a run of three finished tool calls, then `below` more rows, all in the session."""
    await append_messages(live, "above", range(25))
    for name in ("a", "b", "c"):
        cursor = await append_tool_call(live, name)
    if below:
        cursor = await append_messages(live, "below", range(below))
    await expect_projected_cursor(page, cursor)
    # The rows are in before their text is, and each grows when its text arrives.
    await expect(history_of(page)).to_have_attribute("data-layout-settled", "true")


@asynccontextmanager
async def output_streaming_in(page: Page, live: LiveSession) -> AsyncIterator[tuple[list[int], asyncio.Event]]:
    """Stream tail output while the block runs; yield projected cursors and a three-update event."""
    await live.item_started("resize-live", event_pb2.ITEM_KIND_TOOL_CALL, "Bash")
    await live.tool_arguments("resize-live", json.dumps({"command": "tail -f /var/log/test.log"}))
    delivered: list[int] = []
    three_delivered = asyncio.Event()

    async def stream() -> None:
        while True:
            cursor = await live.tool_output_delta("resize-live", f"streamed line {len(delivered)}\n")
            await expect_projected_cursor(page, cursor)
            delivered.append(cursor)
            if len(delivered) >= 3:
                three_delivered.set()

    async with asyncio.TaskGroup() as tasks:
        streaming = tasks.create_task(stream(), name="session-output-stream")
        try:
            yield delivered, three_delivered
        finally:
            streaming.cancel()


@DESKTOP_AND_PHONE
async def test_streaming_message_taller_than_the_viewport_keeps_its_growing_tail_visible(
    view: VisualPage, live: LiveSession
) -> None:
    page = view.page
    history = history_of(page)
    await live.item_started("growing-tail", ASSISTANT_TEXT)
    for number in range(3):
        paragraphs = "\n\n".join("A paragraph in the growing streaming message. " * 16 for _ in range(8))
        marker = f"Visible streaming end {number}."
        cursor = await live.text_delta("growing-tail", f"\n\n{paragraphs}\n\n{marker}")
        await expect_projected_cursor(page, cursor)
        await expect(history.get_by_text(marker, exact=True)).to_be_visible()
        await expect(history).to_have_attribute("data-layout-settled", "true")
        assert await history.locator(".ui-markdown").last.evaluate(
            "message => message.getBoundingClientRect().height > message.closest('[aria-label=\"Session history\"]').clientHeight"
        )
        await expect_history_bottom(page)
    await view.capture(label="Following the end of one tall streaming message")


@pytest.mark.parametrize(
    ("viewport", "resized_viewport"),
    [(DESKTOP, replace(DESKTOP, height=SMALL_MOBILE.height)), (MOBILE, SMALL_MOBILE)],
    ids=["desktop", "phone"],
)
async def test_session_follows_bottom_until_reader_scrolls_up(
    view: VisualPage, live: LiveSession, viewport: Viewport, resized_viewport: Viewport
) -> None:
    page = view.page
    history = history_of(page)
    # Offscreen cards may stay at the placeholder height (~30 px) until scrolled into view.
    # Even then, supply more than two desktop history viewports (2 × 730 px).
    for number in range(52):
        text = f"Test earlier message {number}\n\n" + "A retained paragraph for the reading viewport. " * 8
        await live.message(f"test-scroll-item-{number}", text)
    await live.item_started("test-scroll-tail", ASSISTANT_TEXT)
    await expect_projected_cursor(page, await live.text_delta("test-scroll-tail", "Test tail seed"))
    await expect(page.get_by_text("Test tail seed", exact=True)).to_have_count(1)
    await page.wait_for_function(
        """() => {
            const area = document.querySelector('[aria-label="Session history"]');
            return area.scrollHeight > area.clientHeight * 2 &&
                area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
        }"""
    )

    # One existing card grows through several native deltas, without a new message or scroll.
    for number in range(5):
        await live.text_delta("test-scroll-tail", f"\n\nTest streaming paragraph {number}")
    await expect(page.get_by_text("Test streaming paragraph 4", exact=True)).to_have_count(1)
    await expect_history_bottom(page)
    await page.set_viewport_size(resized_viewport.size)
    await expect_history_bottom(page)

    await history.hover()
    # The app adopts the reader's position at the gesture's scrollend. Rows entering the window can
    # still load and be re-measured after it, and the scroll correction for a re-measure lands a
    # frame after its commit; capture_reading_anchor samples once two consecutive frames agree.
    gesture = await history.evaluate_handle("area => window.__sessionPage.scrollEnded(area)")
    await page.mouse.wheel(0, -600)
    async with asyncio.timeout(30):
        await gesture.evaluate("gesture => gesture.ended")
        reading_anchor = await capture_reading_anchor(history)
    await gesture.dispose()
    await expect_projected_cursor(page, await live.text_delta("test-scroll-tail", "\n\nTest output while reading"))
    await expect_projected_cursor(page, await live.message("test-scroll-next", "Test new message while reading"))
    # Wait for the paint following layout/ResizeObserver, so a premature assertion cannot miss
    # an unwanted jump scheduled by that observer. No elapsed-time delay stands in for rendering.
    await frames(page)
    await expect_reading_anchor(page, reading_anchor)
    await page.set_viewport_size({**resized_viewport.size, "height": resized_viewport.height + 50})
    await frames(page)
    await expect_reading_anchor(page, reading_anchor)
    # A late expansion above the reader can advance scrollTop through browser anchoring.
    # Passing the old bottom that way must not be mistaken for returning to it.
    previous_bottom = await history.evaluate("area => area.scrollHeight - area.clientHeight")
    await history.locator(".ui-markdown").first.evaluate(
        """message => {
            const area = message.closest('[aria-label="Session history"]');
            message.style.minHeight = `${area.scrollHeight}px`;
        }"""
    )
    await frames(page)
    assert await history.evaluate("area => area.scrollTop") > previous_bottom
    await expect_reading_anchor(page, reading_anchor)
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24

    # Scroll events are queued. Grow a rendered item in the same task as returning to the
    # bottom: when that event arrives, the old bottom is already behind the new content.
    # This reproduces a late layout expansion without relying on network/frame timing.
    await history.evaluate(
        """area => {
            area.scrollTo({ top: area.scrollHeight });
            const message = [...area.querySelectorAll('.ui-markdown')].at(-1);
            message.style.minHeight = `${message.offsetHeight + 240}px`;
        }"""
    )
    await expect_history_bottom(page)
    await expect_projected_cursor(page, await live.text_delta("test-scroll-tail", "\n\nTest following again"))
    await expect(page.get_by_text("Test following again", exact=True)).to_have_count(1)
    await expect_history_bottom(page)
    # Increasing the viewport height must keep following too, including browser scroll clamping.
    await page.set_viewport_size(viewport.size)
    await expect_history_bottom(page)


@DESKTOP_AND_PHONE
async def test_a_row_resizing_above_an_upward_scroll_keeps_the_readers_place(
    view: VisualPage, live: LiveSession
) -> None:
    page = view.page
    await expect_projected_cursor(page, await append_messages(live, "scroll-resize", range(40)))
    history = history_of(page)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await wheel(page, -200)
    await expect(history).to_have_attribute("data-layout-settled", "true")
    gesture_distance = 120
    state = await history.evaluate_handle(
        """(area, distance) => {
            const top = area.getBoundingClientRect().top;
            const rows = [...area.querySelectorAll('[data-session-anchor]')];
            // Keep the row above the viewport for the entire upward gesture. A nearby row
            // can enter the viewport before its ResizeObserver measurement is delivered.
            const growing = rows.filter(row => row.getBoundingClientRect().bottom <= top - distance - 2).at(-1);
            const anchor = rows.find(row => row.getBoundingClientRect().bottom > top);
            if (!growing || !anchor) throw new Error('the resize needs mounted rows above the reader');
            const state = {
                area, growing, anchor, top: anchor.getBoundingClientRect().top,
                scrollTop: area.scrollTop, events: [],
                ended: new Promise(resolve => area.addEventListener('scrollend', () => {
                    state.events.push('scrollend');
                    if (state.events.includes('resized')) resolve();
                })),
            };
            area.addEventListener('wheel', () => state.events.push('wheel'));
            return state;
        }""",
        gesture_distance,
    )
    initial_top = await state.evaluate("state => state.scrollTop")
    bounds = await history.bounding_box()
    assert bounds is not None
    cdp = await page.context.new_cdp_session(page)
    gesture = asyncio.create_task(
        cdp.send(
            "Input.synthesizeScrollGesture",
            {
                "x": bounds["x"] + bounds["width"] / 2,
                "y": bounds["y"] + bounds["height"] / 2,
                "gestureSourceType": "mouse",
                "preventFling": True,
                "speed": 60,
                "yDistance": gesture_distance,
            },
        )
    )
    try:
        await page.wait_for_function(
            "initial => document.querySelector('[aria-label=\"Session history\"]').scrollTop < initial", arg=initial_top
        )
        # A remounted row can replace its short loading body with a tall message mid-gesture.
        await state.evaluate(
            """state => {
                const {area, growing} = state;
                if (growing.getBoundingClientRect().bottom > area.getBoundingClientRect().top)
                    throw new Error('the growing row must still be above the viewport');
                const height = growing.getBoundingClientRect().height;
                const observer = new ResizeObserver(() => {
                    if (growing.getBoundingClientRect().height < height + 599) return;
                    observer.disconnect();
                    state.events.push('resized');
                });
                observer.observe(growing);
                growing.style.minHeight = `${height + 600}px`;
            }"""
        )
    finally:
        await gesture
        await cdp.detach()
    await state.evaluate("state => state.ended")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    outcome = await state.evaluate(
        """state => ({
            events: state.events,
            connected: state.anchor.isConnected,
            movement: state.anchor.getBoundingClientRect().top - state.top,
        })"""
    )
    await state.dispose()
    # An application scroll correction can emit its own scrollend before the test's resize
    # observer runs. Native wheel events on both sides prove the resize landed mid-gesture;
    # the last scrollend must follow it, regardless of when the CDP response reached Python.
    resized = outcome["events"].index("resized")
    assert "wheel" in outcome["events"][:resized], outcome
    assert "wheel" in outcome["events"][resized + 1 :], outcome
    assert outcome["events"][-1] == "scrollend", outcome
    assert outcome["connected"], outcome
    # Only the requested scroll should move the line, irrespective of the 600px resize.
    assert abs(outcome["movement"] - gesture_distance) <= 2, (
        f"{outcome}; recent history decisions:\n{await session_view_marks.recent(page, 60)}"
    )


async def test_a_reader_can_scroll_up_through_an_unsent_message_taller_than_the_view(
    view: VisualPage, app: AgentplaneFixture, live: LiveSession
) -> None:
    page = view.page
    await app.set_flag(Flag.COMMAND_ADMISSION_TIMED_OUT)
    composer = page.get_by_role("textbox", name="Message", exact=True)
    await composer.fill("\n".join(f"Test unsent line {number}" for number in range(100)))
    await composer.press("Enter")
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_be_enabled()
    history = history_of(page)
    unsent = history.get_by_role("region", name="Input messages", exact=True)
    await expect_history_bottom(page)
    # The unsent message waits below the last history row, so the reader scrolls through the tail alone.
    assert await unsent.evaluate(
        "tail => tail.offsetHeight > tail.closest('[aria-label=\"Session history\"]').clientHeight + 400"
    )

    await wheel(page, -300)
    await expect(history).to_have_attribute("data-scroll-mode", "reading")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24
    extent = await history.evaluate("area => area.scrollHeight")
    async with holding_still(page, unsent):
        await expect_projected_cursor(page, await append_messages(live, "unsent-tail-reader", range(1)))
        await page.wait_for_function(
            "extent => document.querySelector('[aria-label=\"Session history\"]').scrollHeight > extent", arg=extent
        )


async def test_small_upward_scroll_stays_detached_when_tail_streams(view: VisualPage, live: LiveSession) -> None:
    """A streamed update during a slow, sub-slack mouse scroll must not reattach following."""
    page = view.page
    for number in range(18):
        cursor = await live.message(
            f"slow-scroll-item-{number}", f"Earlier message {number}. " + "A retained paragraph. " * 8
        )
    await expect_projected_cursor(page, cursor)
    await live.item_started("slow-scroll-tail", ASSISTANT_TEXT)
    await expect_projected_cursor(page, await live.text_delta("slow-scroll-tail", "Tail seed"))

    history = history_of(page)
    await expect_history_bottom(page)
    await frames(page)
    initial_scroll_top = await history.evaluate("area => area.scrollTop")
    gesture = await history.evaluate_handle(
        """area => {
            const state = { events: [], ended: new Promise(resolve => {
                area.addEventListener("scrollend", () => {
                    state.events.push("scrollend");
                    resolve();
                }, { once: true });
            }) };
            const observer = new MutationObserver(() => {
                if (area.textContent.includes("Small-scroll stream update")) {
                    observer.disconnect();
                    requestAnimationFrame(() => state.events.push("stream-rendered"));
                }
            });
            observer.observe(area, { subtree: true, childList: true, characterData: true });
            return state;
        }"""
    )
    bounds = await history.bounding_box()
    assert bounds is not None
    # Keep one native mouse gesture open while streaming updates, within the 24px follow slack.
    cdp = await page.context.new_cdp_session(page)
    scroll_gesture = asyncio.create_task(
        cdp.send(
            "Input.synthesizeScrollGesture",
            {
                "x": bounds["x"] + bounds["width"] / 2,
                "y": bounds["y"] + bounds["height"] / 2,
                "gestureSourceType": "mouse",
                "preventFling": True,
                "speed": 10,
                "yDistance": 20,
            },
        )
    )
    try:
        await page.wait_for_function(
            """initial => {
                const area = document.querySelector('[aria-label="Session history"]');
                const gap = area.scrollHeight - area.scrollTop - area.clientHeight;
                return area.scrollTop < initial && gap > 0 && gap < 24;
            }""",
            arg=initial_scroll_top,
        )

        tail_markdown = history.locator(".ui-markdown").last
        previous_height = await tail_markdown.evaluate("message => message.getBoundingClientRect().height")
        updated = await live.text_delta(
            "slow-scroll-tail", "\n\nSmall-scroll stream update\n\n" + "Streaming continuation. " * 240
        )
        await expect_projected_cursor(page, updated)
        await expect(page.get_by_text("Small-scroll stream update", exact=True)).to_have_count(1)
        await page.wait_for_function(
            """previous => {
                const messages = document.querySelectorAll('[aria-label="Session history"] .ui-markdown');
                return messages.length > 0 && messages[messages.length - 1].getBoundingClientRect().height > previous + 24;
            }""",
            arg=previous_height,
        )
        await frames(page)
    finally:
        await scroll_gesture
        await cdp.detach()

    async with asyncio.timeout(5):
        await gesture.evaluate("state => state.ended")
    events_after_scrollend = await gesture.evaluate("state => state.events")
    assert events_after_scrollend.index("stream-rendered") < events_after_scrollend.index("scrollend"), (
        f"expected the streamed update to render before scrollend: {events_after_scrollend}"
    )
    await frames(page)
    bottom_gap = await history.evaluate("area => area.scrollHeight - area.scrollTop - area.clientHeight")
    assert bottom_gap > 24, f"streaming growth pulled the reader back to the bottom (gap={bottom_gap:.1f}px)"
    await gesture.dispose()


async def test_opening_a_call_while_output_streams_in_keeps_it_collapsible(view: VisualPage, live: LiveSession) -> None:
    page = view.page
    await append_run_among_rows(page, live, below=40)
    run = history_of(page).locator("[data-session-anchor]").filter(has_text="3 tool calls")
    await read_at(page, run, 0.1)

    call, card = tool_call_in(run, "a")
    show_all = call.get_by_role("button", name="Show all 60 lines")
    async with output_streaming_in(page, live) as (delivered, three_delivered):
        async with holding_still(page, run, rest_first=False):
            await run.locator(".ui-disclosure-summary").first.click()
            await expect(call).to_be_visible()
        async with holding_still(page, card, rest_first=False):
            await call.locator(".ui-disclosure-summary").first.click()
            await expect(show_all).to_be_visible()
        await three_delivered.wait()
        await read_at(page, show_all, 0.3)
        collapse, _ = await scroll_into_tool_output(page, call, show_all)
        await collapse.click()
        await expect(collapse).to_have_attribute("aria-expanded", "false")
    assert len(delivered) >= 3, "the tail's output was not arriving while the call was opened"


@pytest.mark.parametrize("leaving", ["opening a row", "scrolling up"])
@DESKTOP_AND_PHONE
async def test_a_reader_away_from_the_end_of_a_live_session_can_jump_back_to_it(
    view: VisualPage, live: LiveSession, leaving: str
) -> None:
    """The session is running. A reader who has left its end, by scrolling up or by opening a row that
    grew past the view, is shown that they are not following it; one click returns to the end, and
    following resumes."""
    page = view.page
    await append_run_among_rows(page, live, below=8)
    history = history_of(page)
    jump = page.get_by_role("button", name="Jump to latest")
    await expect_history_bottom(page)
    await expect(jump).to_have_count(0)

    if leaving == "opening a row":
        await (
            history.locator("[data-session-anchor]")
            .filter(has_text="3 tool calls")
            .locator(".ui-disclosure-summary")
            .first.click()
        )
    else:
        await wheel(page, -1500)
    await expect(jump).to_be_visible()
    # Events keep arriving; the reader is not carried along.
    await expect_projected_cursor(page, await append_messages(live, "arriving", range(3)))
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24

    await jump.click()
    await expect_history_bottom(page)
    await expect(jump).to_have_count(0)
    await expect_projected_cursor(page, await append_messages(live, "following-again", range(3, 6)))
    await expect_history_bottom(page)


async def open_paged_history(page: Page, app: AgentplaneFixture, earlier: list[str]) -> Locator:
    latest = [
        f"Recent message {number:03d}: " + "Measured variable-height text. " * (number % 4 + 1) for number in range(100)
    ]
    await app.paged_history(earlier, latest)
    await install_history_recorders(page)
    await app.mount_session(RUNNING_SESSION)
    history = history_of(page)
    await expect(history.get_by_text(latest[-1], exact=True)).to_be_visible()
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await expect_history_bottom(page)
    await history.hover()
    return history


async def test_return_to_reading_position(view: VisualPage, app: AgentplaneFixture) -> None:
    page = view.page
    initial = [f"Message {n}" for n in range(150)]
    await app.paged_history([], initial)
    await app.mount_session(RUNNING_SESSION)
    history = history_of(page)
    await expect(history.get_by_text(initial[-1], exact=True)).to_be_in_viewport()
    await history.hover()
    await wheel(page, -1200)
    await expect(history).to_have_attribute("data-scroll-mode", "reading")
    await frames(page)
    message = history.get_by_text(initial[100], exact=True)
    await expect(message).to_be_in_viewport()
    offset = await message.evaluate("node => node.getBoundingClientRect().top")
    route = await page.evaluate("location.hash")
    await page.evaluate("location.hash = '/'")
    await expect(history).to_have_count(0)
    await app.paged_history([], initial + [f"New {n}" for n in range(500)])
    await page.evaluate("route => location.hash = route", route)
    await expect(message).to_be_in_viewport()
    await expect(history).to_have_attribute("data-layout-settled", "true")
    assert await message.evaluate("node => node.getBoundingClientRect().top") == pytest.approx(offset, abs=1)
    await view.capture(name="returned-reading")
    await history.get_by_role("button", name="Jump to latest").click()
    await expect(history.get_by_text("New 499", exact=True)).to_be_in_viewport()


async def test_return_across_history_gap(view: VisualPage, app: AgentplaneFixture) -> None:
    page = view.page
    initial = [f"Before leaving {n}" for n in range(100)]
    await app.paged_history([], initial)
    await app.mount_session(RUNNING_SESSION)
    history = history_of(page)
    await expect(history.get_by_text(initial[-1], exact=True)).to_be_in_viewport()
    route = await page.evaluate("location.hash")
    await page.evaluate("location.hash = '/'")
    await expect(history).to_have_count(0)
    latest = [f"While away {n}" for n in range(500)]
    await app.paged_history([], initial + latest)
    await page.evaluate("route => location.hash = route", route)
    await expect(history.get_by_text(latest[-1], exact=True)).to_be_in_viewport()
    await view.capture(name="returned-latest")
    await page.get_by_role("button", name="Jump to where I left off").click()
    await expect(history.get_by_text(initial[-1], exact=True)).to_be_in_viewport()
    await expect(history.get_by_text("New since your last visit")).to_be_in_viewport()
    await history.hover()
    await wheel(page, 240)
    await expect(history.get_by_text(latest[0], exact=True)).to_be_in_viewport()
    await view.capture(name="returned-previous")
    await page.get_by_role("button", name="Jump to latest").click()
    await expect(history.get_by_text(latest[-1], exact=True)).to_be_in_viewport()
    await page.get_by_role("button", name="Jump to where I left off").click()
    await history.hover()
    for n in (0, 150):
        await wheel(page, 240)
        await expect(history.get_by_text(latest[n], exact=True)).to_be_in_viewport()
        await wheel(page, 20_000)
        await expect(history.get_by_text(latest[n + 149], exact=True)).to_be_in_viewport()
    await wheel(page, 240)
    await expect(history.get_by_text(latest[300], exact=True)).to_be_in_viewport()
    await wheel(page, 40_000)
    await expect(history.get_by_text(latest[-1], exact=True)).to_be_in_viewport()


async def expect_earlier_rows_committed(page: Page, since: float) -> None:
    await page.wait_for_function(
        """since => {
            const states = window.__sessionViewTiming.events().filter(({ event }) => event.kind === 'older-state');
            const before = states.findLast(({ at }) => at < since);
            return before && states.some(({ at, event }) =>
                at >= since && !event.loading && event.rowCount > before.event.rowCount
            );
        }""",
        arg=since,
    )


async def hold_page_at_the_history_start(page: Page, app: AgentplaneFixture, history: Locator) -> None:
    # Ask for a page, then leave a small distance above the viewport for the next gesture to travel.
    await app.hold_earlier_history(True)
    await wheel(page, -20_000)
    await expect(history.get_by_role("status", name="Waiting for Earlier messages", exact=True)).to_be_visible()
    await wheel(page, 160)
    await frames(page)


@pytest.mark.parametrize("viewport", [MOBILE_TOUCH], ids=["phone"])
async def test_an_older_page_landing_mid_gesture_does_not_move_the_reader(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    page = view.page
    history = await open_paged_history(page, app, [f"Earlier message {n:03d}" for n in range(100)])
    await hold_page_at_the_history_start(page, app, history)

    bounds = await history.bounding_box()
    assert bounds is not None
    x = bounds["x"] + bounds["width"] / 2
    y = bounds["y"] + bounds["height"] / 4
    cdp = await page.context.new_cdp_session(page)
    gesture = await history.evaluate_handle("area => window.__sessionPage.scrollEnded(area)")
    began = await page.evaluate("performance.now()")
    try:
        # Scroll to the top and hold the finger still. Releasing the response does not depend on
        # fitting between a wheel message and Chromium's automatic scrollend.
        await cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": x, "y": y}]})
        for fraction in (0.1, 0.3, 0.5):
            await cdp.send(
                "Input.dispatchTouchEvent",
                {"type": "touchMove", "touchPoints": [{"x": x, "y": y + bounds["height"] * fraction}]},
            )
        await page.wait_for_function("() => document.querySelector('[aria-label=\"Session history\"]').scrollTop === 0")
        anchor = await capture_reading_anchor(history)
        await app.hold_earlier_history(False)
        await expect_earlier_rows_committed(page, began)
        await expect(history).to_have_attribute("data-layout-settled", "true")
        await expect_reading_anchor(page, anchor)
    finally:
        await cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        await cdp.detach()
    async with asyncio.timeout(10):
        await gesture.evaluate("gesture => gesture.ended")
    await gesture.dispose()
    await expect_reading_anchor(page, anchor)
    events = await session_view_marks.events(page, since=began)
    touched = next(
        entry.at
        for entry in events
        if isinstance(entry.event, session_view_marks.Input)
        and entry.event.source == "touch"
        and entry.event.direction == "up"
    )
    landed = next(
        entry.at
        for entry in events
        if isinstance(entry.event, session_view_marks.OlderState) and not entry.event.loading
    )
    ended = next(entry.at for entry in events if isinstance(entry.event, session_view_marks.ScrollEnd))
    assert touched < landed < ended, session_view_marks.as_json_lines(events)
    await view.capture(label="Reading position after earlier messages arrive")


async def test_scrolling_up_continuously_through_a_landing_older_page_does_not_jump_to_the_bottom(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    page = view.page
    history = await open_paged_history(page, app, [f"Earlier message {n:03d}" for n in range(180)])
    await hold_page_at_the_history_start(page, app, history)
    initial_top = await history.evaluate("area => area.scrollTop")
    bounds = await history.bounding_box()
    assert bounds is not None
    began = await page.evaluate("performance.now()")
    cdp = await page.context.new_cdp_session(page)
    gesture = asyncio.create_task(
        cdp.send(
            "Input.synthesizeScrollGesture",
            {
                "x": bounds["x"] + bounds["width"] / 2,
                "y": bounds["y"] + bounds["height"] / 2,
                "gestureSourceType": "mouse",
                "preventFling": True,
                "speed": 180,
                "yDistance": 700,
            },
        )
    )
    try:
        await page.wait_for_function(
            """before => document.querySelector('[aria-label="Session history"]').scrollTop < before""", arg=initial_top
        )
        await app.hold_earlier_history(False)
        await expect_earlier_rows_committed(page, began)
    finally:
        await gesture
        await cdp.detach()
    await expect(history).to_have_attribute("data-layout-settled", "true")
    await expect(history).to_have_attribute("data-scroll-mode", "reading")
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24
    events = await session_view_marks.events(page, since=began)
    landed = next(
        entry.at
        for entry in events
        if isinstance(entry.event, session_view_marks.OlderState) and not entry.event.loading
    )
    wheels = [
        entry.at
        for entry in events
        if isinstance(entry.event, session_view_marks.Input)
        and entry.event.source == "wheel"
        and entry.event.direction == "up"
    ]
    assert wheels[0] < landed < wheels[-1], session_view_marks.as_json_lines(events)
    assert not any(isinstance(entry.event, session_view_marks.Follow) and entry.event.following for entry in events)


async def test_repeated_pagination_through_wildly_uneven_row_heights_keeps_the_reader_s_place(
    view: VisualPage, app: AgentplaneFixture
) -> None:
    page = view.page
    # Enough retained messages for six 300-entry pages and any extra pages needed to fill the view.
    earlier = [
        f"Short {n:04d}"
        if n % 3
        else f"Tall message {n:04d}\n\n" + "\n\n".join(["A much longer measured paragraph of reading text. " * 20] * 3)
        for n in range(1200)
    ]
    history = await open_paged_history(page, app, earlier)
    loading = history.get_by_role("status", name="Waiting for Earlier messages", exact=True)
    for cycle in range(6):
        await app.hold_earlier_history(True)
        began = await page.evaluate("performance.now()")
        distance = await history.evaluate("area => area.scrollHeight")
        anchor = await wheel_and_capture_anchor_at_scrollend(page, history, -distance)
        await expect(loading).to_be_visible()
        await app.hold_earlier_history(False)
        await expect_earlier_rows_committed(page, began)
        await expect(loading).to_have_count(0)
        await expect(history).to_have_attribute("data-layout-settled", "true")
        try:
            await expect_reading_anchor(page, anchor)
        except PlaywrightTimeoutError:
            trace = session_view_marks.as_json_lines(await session_view_marks.events(page, since=began))
            raise AssertionError(f"cycle {cycle} anchor={anchor}\n{trace}") from None
    await view.capture(label="Reader anchored among uneven earlier messages")


if __name__ == "__main__":
    pytest_bazel.main()
