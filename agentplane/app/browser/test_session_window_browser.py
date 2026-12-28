"""Real-browser acceptance for a Session's window: one stream, paged back into, resumed after a gap."""

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from urllib.parse import urlsplit

import pytest_bazel
from playwright.async_api import Page, Request, Route, expect

from agentplane.app.testing.history_requests import older_page_bound, window_read
from agentplane.app.testing.session_browser import SessionBrowser, append_items, message_composer
from agentplane.frontend.sessions.testing.history_interactions import (
    capture_reading_anchor,
    expect_reading_anchor,
    frames,
)
from agentplane.history_service.api import history_service_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf

HISTORY = "**/upstream/history/agentplane.history_service.HistoryService/"


def _follows(requests: list[Request]) -> list[history_service_pb2.FollowSessionRequest]:
    return [
        read
        for request in requests
        if isinstance(read := window_read(request), history_service_pb2.FollowSessionRequest)
    ]


def _openings(requests: list[Request]) -> list[Request]:
    """The turn listings that opened a window."""
    return [
        request for request in requests if isinstance(window_read(request), history_service_pb2.ListSessionTurnsRequest)
    ]


def _recording_requests(page: Page) -> list[Request]:
    """Every request the page makes from now on."""
    requests: list[Request] = []

    # Playwright cannot register a builtin method such as `list.append` as a handler.
    def record(request: Request) -> None:
        requests.append(request)

    page.on("request", record)
    return requests


@dataclass
class _HeldPages:
    """Set once the browser asks for a page before its oldest row; that request waits for `release`."""

    asked: asyncio.Event = field(default_factory=asyncio.Event)
    release: asyncio.Event = field(default_factory=asyncio.Event)


@asynccontextmanager
async def _holding_older_pages(page: Page) -> AsyncIterator[_HeldPages]:
    held = _HeldPages()

    async def hold(route: Route) -> None:
        if older_page_bound(route.request) is None:
            await route.fallback()
            return
        held.asked.set()
        await held.release.wait()
        await route.continue_()

    await page.route(HISTORY + "ReadSessionEvents", hold)
    try:
        yield held
    finally:
        held.release.set()
        # Keep the released route until page close, like test_session_browser.route_once.
        # Removing the last route disables Chromium interception while the next live request
        # starts, which can leave that request paused forever (see PR #10094).


async def open_without_saved_history(page: Page) -> None:
    """Exercise initial pagination even though the seeding document saw every row arrive live."""
    url = page.url
    # Leave the app before deleting its checkpoint so a pending write cannot recreate it.
    await page.goto(urlsplit(url)._replace(path="/auth/me", query="", fragment="").geturl())
    await page.evaluate("navigator.storageBuckets.delete('agentplane-history')")
    await page.goto(url)


async def test_a_growing_session_stays_one_stream_and_scrolling_back_keeps_the_reader_s_place(
    session_browser: SessionBrowser,
) -> None:
    page = session_browser.page
    session_browser.opened.replay.set()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible(timeout=30_000)
    appended = range(130)
    latest = append_items(session_browser, "window-item", appended)
    await expect(page.locator(f'[data-projection-cursor="{latest.cursor}"]')).to_have_count(1, timeout=30_000)

    # Opened now, the session is longer than its opening: older turns are still a page away.
    requests = _recording_requests(page)
    await open_without_saved_history(page)
    await expect(page.locator(f'[data-projection-cursor="{latest.cursor}"]')).to_have_count(1, timeout=30_000)
    await expect(page.get_by_text("Window message 129", exact=False)).to_be_visible()
    composer = message_composer(page)
    await composer.fill("Draft retained while the session grows")
    # Virtualization keeps only the measured viewport and overscan mounted, not every row appended.
    assert await page.locator("[data-session-anchor]").count() < len(appended)
    # The opening's turns fill more than a screen: nothing more loads before the reader scrolls up.
    await frames(page)
    assert not [request for request in requests if older_page_bound(request) is not None]

    history = page.get_by_role("region", name="Session history", exact=True)
    loading = history.get_by_role("status", name="Waiting for Earlier messages", exact=True)
    await history.hover()
    async with _holding_older_pages(page) as held:
        # Reaching the top asks for the page before it. Sample the reader's row while that page is
        # still on its way, once the gesture has ended and two consecutive frames agree.
        gesture = await history.evaluate_handle("area => window.__sessionPage.scrollEnded(area)")
        await page.mouse.wheel(0, -10_000)
        async with asyncio.timeout(30):
            await held.asked.wait()
            await gesture.evaluate("gesture => gesture.ended")
            anchor = await capture_reading_anchor(history)
        await gesture.dispose()
        await expect(loading).to_be_visible()
        await page.screenshot(path=undeclared_outputs_dir() / "session-window-loading-earlier.png")
        held.release.set()
        # The page lands above the reader, whose row stays where it was.
        await expect(loading).to_have_count(0)
        await expect_reading_anchor(page, anchor)

    # The tail grows by more than a screen while the reader stays back in the session: its rows
    # arrive on the same stream, and the row the reader is at does not move.
    latest = append_items(session_browser, "window-item", range(130, 165))
    try:
        await expect(page.locator(f'[data-projection-cursor="{latest.cursor}"]')).to_have_count(1, timeout=30_000)
    except AssertionError as error:
        # Best-effort evidence must neither wedge the test nor replace its browser assertion.
        try:
            async with asyncio.timeout(10):
                summary = await session_browser.content.session_summary(session_browser.source.session_id)
                if summary is None:
                    raise AssertionError("History has no Session summary for the seeded session")
                browser_cursor = await page.locator("[data-projection-cursor]").get_attribute("data-projection-cursor")
                (undeclared_outputs_dir() / "session-window-projection-gap.json").write_text(
                    json.dumps(
                        {
                            "expected": latest.cursor,
                            "committed": summary.committed_cursor,
                            "browser": browser_cursor,
                            "follows": [following.after_cursor for following in _follows(requests)],
                        }
                    )
                )
                error.add_note("Projection diagnostics saved to session-window-projection-gap.json")
        except Exception as diagnostic_error:
            error.add_note(f"Projection diagnostics unavailable ({type(diagnostic_error).__name__})")
        raise
    restored = page.locator(f'[data-session-anchor="{anchor["cursor"]}"]')
    await expect(restored).to_have_count(1)
    assert abs(await restored.evaluate("row => row.getBoundingClientRect().top") - anchor["top"]) <= 2
    await expect(composer).to_have_value("Draft retained while the session grows")

    # The window opened once since the reload and moved only by following on and loading older
    # pages into it: at least one for the one time the reader reached its top. Not pinned to
    # exactly one: loadOlderAtTop keeps asking for another page while scrollTop is within a full
    # screen of the top.
    assert len(_openings(requests)) == 1
    after = [following.after_cursor for following in _follows(requests)]
    assert after == sorted(after)
    assert [request for request in requests if older_page_bound(request) is not None]
    await page.screenshot(path=undeclared_outputs_dir() / "session-window-retained-reader.png")


async def test_a_session_shorter_than_the_eager_load_shows_in_full_without_a_scroll(
    session_browser: SessionBrowser,
) -> None:
    """A session this short (with the eager initial load's headroom) loads in full up front, not
    via a separate request a scroll -- or a too-short-tail safety net -- would otherwise trigger."""
    page = session_browser.page
    session_browser.opened.replay.set()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible(timeout=30_000)
    latest = append_items(session_browser, "short-item", range(32))
    await expect(page.locator(f'[data-projection-cursor="{latest.cursor}"]')).to_have_count(1, timeout=30_000)

    # Opened again in a view taller than the whole (short) session: there is no scrollbar, and
    # nothing for the reader to ever scroll up to -- the eager initial load already covers it all.
    await page.set_viewport_size({"width": 1280, "height": 8000})
    await open_without_saved_history(page)
    await expect(page.get_by_text("Window message 031", exact=False)).to_be_visible(timeout=30_000)
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    history = page.get_by_role("region", name="Session history", exact=True)
    await expect(history.get_by_role("status")).to_have_count(0)
    assert await history.evaluate("area => area.scrollHeight <= area.clientHeight")
    await page.screenshot(
        path=undeclared_outputs_dir() / "session-window-short-loaded-in-full.png",
        clip={"x": 0, "y": 0, "width": 1280, "height": 1000},
    )

    requests = _recording_requests(page)
    await history.hover()
    await page.mouse.wheel(0, -10_000)
    await frames(page)
    await frames(page)
    # The whole session already loaded eagerly; scrolling up asks for nothing more.
    assert not [request for request in requests if older_page_bound(request) is not None]


async def test_a_long_offline_gap_resumes_the_same_stream_without_losing_the_draft(
    session_browser: SessionBrowser,
) -> None:
    page, store, source = session_browser.page, session_browser.store, session_browser.source
    session_browser.opened.replay.set()
    await page.get_by_text("Test retained prefix", exact=True).wait_for(state="visible")
    (session,) = await store.list_sessions()
    composer = message_composer(page)
    await composer.fill("Draft retained across a long offline gap")
    document = await page.evaluate_handle("document")
    await expect(page.locator(f'[data-projection-cursor="{source.entries[-1].cursor}"]')).to_have_count(1)
    reached = source.entries[-1].cursor
    requests = _recording_requests(page)

    def following(request: Request) -> bool:
        return isinstance(window_read(request), history_service_pb2.FollowSessionRequest)

    await page.context.set_offline(True)
    try:
        # Offline fails only new requests; the live stream ends with its connection.
        async with page.expect_event("requestfailed", predicate=following):
            await session_browser.ingress.drop_connections()
        latest = append_items(session_browser, "offline-item", range(70))
        await session_browser.history.service.folded(session.id, latest.cursor)
        await expect(composer).to_have_value("Draft retained across a long offline gap")
        async with page.expect_response(lambda response: following(response.request) and response.ok):
            await page.context.set_offline(False)
        await expect(page.locator(f'[data-projection-cursor="{latest.cursor}"]')).to_have_count(1, timeout=30_000)
        await expect(page.get_by_text("Window message 069", exact=False)).to_be_visible()
        await expect(composer).to_have_value("Draft retained across a long offline gap")
        assert await document.evaluate("original => original === document")
        # The gap is followed from the cursor the reader had reached, without opening the window again.
        assert {read.after_cursor for read in _follows(requests)} == {reached}
        assert not _openings(requests)
        await page.screenshot(path=undeclared_outputs_dir() / "session-long-offline-recovery.png")
    finally:
        await page.context.set_offline(False)
        await document.dispose()


if __name__ == "__main__":
    pytest_bazel.main()
