"""Real-browser coverage of Session behavior through the built SPA and app service."""

import asyncio
from collections.abc import AsyncIterator
from functools import partial
from uuid import UUID

import pytest
import pytest_bazel
from playwright.async_api import Page, Request, Route, expect

from agentplane.app.browser.session_browser_helpers import (
    HISTORY,
    follows,
    opens_window,
    reads_session,
    recording_requests,
    route_once,
    side_reads,
)
from agentplane.app.browser.session_browser_navigation_helpers import Navigation, _seed_navigation_sessions
from agentplane.app.testing import session_view_marks
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.history_requests import older_page_bound, window_read
from agentplane.app.testing.replication_source import ENVIRONMENT, SESSION, ReplicationSource
from agentplane.app.testing.session_browser import BrowserApp, SessionBrowser, create_browser_session, message_composer
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.frontend.sessions.testing.history_interactions import expect_projected_cursor, frames
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.history import History
from agentplane.proto import event_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.capture import VisualPage


async def test_archived_session_page_survives_deleted_environment_and_reload(
    review_view: VisualPage,
    browser_app: BrowserApp,
    store: SessionHTTP,
    event_logs: SessionHistory,
    history: History,
    session_source: ReplicationSource,
    environment: EnvironmentCluster,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    page = review_view.page
    session_id = await event_logs.seed(ENVIRONMENT, SESSION)
    await create_browser_session(session_dispatcher, session_id, session_source, environment)
    await history.set_attached(session_id, session_source.attached)
    await history.record(session_id, session_source.entries)
    await environment.remove_environment()
    await store.rename(session_id, "Test archived session")
    async with browser_app as (app, ingress):
        await app.login(page)
        url = f"{ingress.url}/#/sessions/{session_id}"
        await page.goto(url)
        await expect_projected_cursor(page, session_source.entries[-1].cursor)
        await expect(page.get_by_role("textbox", name="Session name", exact=True)).to_have_value(
            "Test archived session"
        )
        await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
        async with asyncio.timeout(15):
            scope = await page.evaluate(
                """async () => {
                    await navigator.serviceWorker.register('/sw.js');
                    return (await navigator.serviceWorker.ready).scope;
                }"""
            )
        assert scope == f"{ingress.url}/"
        await expect(
            page.get_by_text(
                "Session detached. The previous Environment was deleted. You can still read the conversation.",
                exact=True,
            )
        ).to_be_visible()
        await expect(message_composer(page)).to_be_enabled()
        await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_disabled()
        await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
        await expect(page.get_by_role("img", name="Streaming", exact=True)).to_have_count(0)
        await expect(page.get_by_role("img", name="Incomplete", exact=True)).to_have_count(1)
        await page.reload()
        await expect(page).to_have_url(url)
        await expect_projected_cursor(page, session_source.entries[-1].cursor)
        await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
        await expect(
            page.get_by_text(
                "Session detached. The previous Environment was deleted. You can still read the conversation.",
                exact=True,
            )
        ).to_be_visible()
        await expect(page.get_by_role("navigation").get_by_text("Test archived session", exact=True)).to_be_visible()
        await review_view.capture(label="Archived Session after reload")
        assert await event_logs.events(session_id, limit=100) == session_source.entries


@pytest.fixture
async def navigation(
    page: Page,
    browser_app: BrowserApp,
    store: SessionHTTP,
    event_logs: SessionHistory,
    history: History,
    environment: EnvironmentCluster,
    session_dispatcher: SessionDispatcherClient,
) -> AsyncIterator[Navigation]:
    """The seeded navigation sessions and their sources, with `page` logged in to the app's ingress."""
    sessions, sources = await _seed_navigation_sessions(
        event_logs, history, store, session_dispatcher, environment, count=2
    )
    async with browser_app as (app, ingress):
        await app.login(page)
        yield sessions, sources, ingress


async def test_switching_sessions_opens_at_tail_then_restores_reading_position(
    page: Page, navigation: Navigation
) -> None:
    sessions, _, ingress = navigation
    await page.goto(f"{ingress.url}/#/sessions/{sessions[0]}")
    await page.get_by_text("Session 0 message 129", exact=True).wait_for(state="visible")
    await page.get_by_role("region", name="Session history", exact=True).hover()
    # The opening holds message 40 (well up from the tail) but not the session's start;
    # scrolling all the way up lands at the top of what's already loaded -- mounting message 40 --
    # and, being within a screen of that top, triggers the fetch for the page before it.
    async with page.expect_request(lambda request: older_page_bound(request) is not None):
        await page.mouse.wheel(0, -10_000)
    await expect(page.get_by_text("Session 0 message 40", exact=True)).to_be_visible()
    for number in (1, 0):
        async with page.expect_request(partial(opens_window, session=sessions[number])):
            await page.locator(
                ".agentplane-sidebar-list-row-name", has_text=f"Test navigation session {number}"
            ).click()
        await expect(page.get_by_role("textbox", name="Session name", exact=True)).to_have_value(
            f"Test navigation session {number}"
        )
        expected = 129 if number == 1 else 40
        await expect(page.get_by_text(f"Session {number} message {expected}", exact=True)).to_be_in_viewport()
    await page.screenshot(path=undeclared_outputs_dir() / "session-navigation.png")


async def test_returning_to_a_session_lays_its_rows_out_at_the_heights_they_had(
    page: Page, navigation: Navigation
) -> None:
    """The history lays an unmeasured row out at a flat guess; one it has read before, at the height
    it read. Rows read on a session's first visit are laid out at those heights on the return."""
    sessions, _, ingress = navigation
    await page.goto(f"{ingress.url}/#/sessions/{sessions[0]}")
    await expect(page.get_by_text("Session 0 message 129", exact=True)).to_be_visible(timeout=30_000)
    for number in (1, 0):
        await page.locator(".agentplane-sidebar-list-row-name", has_text=f"Test navigation session {number}").click()
        await expect(page.get_by_text(f"Session {number} message 129", exact=True)).to_be_visible(timeout=30_000)
    remembered = [entry.error for entry in await session_view_marks.estimate_errors(page) if entry.remembered]
    assert remembered, "no row on the return was laid out from what the first visit read"
    assert max(abs(error) for error in remembered) <= 2, remembered


async def test_returning_to_a_session_reads_only_what_changed_while_the_reader_was_away(
    page: Page, navigation: Navigation, history: History
) -> None:
    sessions, sources, ingress = navigation
    requests = recording_requests(page)

    def of(session: UUID, since: int = 0) -> list[Request]:
        return [request for request in requests[since:] if reads_session(request, session)]

    async def open_session(number: int) -> None:
        async with page.expect_request(partial(opens_window, session=sessions[number])):
            await page.locator(
                ".agentplane-sidebar-list-row-name", has_text=f"Test navigation session {number}"
            ).click()

    region = page.get_by_role("region", name="Session history", exact=True)
    await page.goto(f"{ingress.url}/#/sessions/{sessions[0]}")
    await expect_projected_cursor(page, sources[0].entries[-1].cursor)
    await expect(page.get_by_text("Session 0 message 129", exact=True)).to_be_visible()
    await region.hover()
    # The page before the opening holds the rest of the session.
    async with page.expect_request(lambda request: older_page_bound(request) is not None):
        await page.mouse.wheel(0, -10_000)
    await expect(page.get_by_text("Session 0 message 40", exact=True)).to_be_visible()
    await expect(region.get_by_role("status", name="Waiting for Earlier messages", exact=True)).to_have_count(0)

    await open_session(1)
    await expect(page.get_by_text("Session 1 message 129", exact=True)).to_be_visible()
    # A message lands in the session while the reader is elsewhere.
    source = sources[0]
    left_through = source.entries[-1].cursor
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(
                item_id="test-navigation-item-away", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT
            )
        )
    )
    source.append(
        event_pb2.Event(
            item_completed=event_pb2.ItemCompleted(
                item_id="test-navigation-item-away", text="Session 0 message while away"
            )
        )
    )
    await history.record(sessions[0], source.entries[-2:])

    mark = len(requests)
    resume = asyncio.Event()

    async def hold_follow(route: Route) -> None:
        await resume.wait()
        await route.continue_()

    await route_once(page, HISTORY + "FollowSession", hold_follow)
    await open_session(0)
    catchup = page.locator("[data-session-catchup]")
    try:
        await expect(catchup).to_be_attached()
        await expect(page.get_by_text("Session 0 message 40", exact=True)).to_be_in_viewport()
        await page.screenshot(path=undeclared_outputs_dir() / "session-return-catching-up.png")
    finally:
        resume.set()
    await expect(catchup).to_have_count(0)
    await expect(page.get_by_text("Session 0 message 40", exact=True)).to_be_in_viewport()
    await region.get_by_role("button", name="Jump to latest").click()
    await expect(page.get_by_text("Session 0 message while away", exact=True)).to_be_in_viewport(timeout=30_000)
    await page.screenshot(path=undeclared_outputs_dir() / "session-returned-to.png")
    # Nothing held is read again: the session is followed on from where the reader left it.
    returned = of(sessions[0], mark)
    assert [following.after_cursor for following in follows(returned)] == [left_through]
    assert all(isinstance(window_read(request), history_service_pb2.FollowSessionRequest) for request in returned)

    # The page loaded before the reader left is still held: the session's start is already there.
    await region.hover()
    await expect(page.get_by_text("Session 0 message 0", exact=True)).to_have_count(0)
    for _ in range(4):
        await page.mouse.wheel(0, -10_000)
        await frames(page)
    await expect(page.get_by_text("Session 0 message 0", exact=True)).to_be_visible()
    assert not [request for request in of(sessions[0], mark) if older_page_bound(request) is not None]


async def test_browser_replays_streams_and_reloads_one_exact_session(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=" and live suffix")))
    complete_text = "Test retained prefix and live suffix"
    await expect(page.get_by_text(complete_text, exact=True)).to_be_visible()
    requests = recording_requests(page)
    source.append(
        event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id="test-browser-item", text=complete_text))
    )
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-browser-later", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-later", text="Test later item")))
    await expect(page.get_by_text("Test later item", exact=True)).to_be_visible()
    # Bodies within their budgets come with the stream: nothing is read beside it.
    assert side_reads(requests) == []
    source.attached.active_turn_id = ""
    source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_COMPLETED)
        )
    )
    await expect(page.get_by_role("img", name="Streaming", exact=True)).to_have_count(0)
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()

    # Reload replaces the JS document, including component memory and its folded rows. Durable
    # synchronization must rebuild the same text once, not append the prefix to the live card a second time.
    await page.reload()
    await expect(page.get_by_text(complete_text, exact=True)).to_have_count(1)
    await expect(page.get_by_role("img", name="Streaming", exact=True)).to_have_count(0)
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    assert await session_browser.event_logs.events(session.id, limit=100) == source.entries


if __name__ == "__main__":
    pytest_bazel.main()
