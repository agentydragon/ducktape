"""Real-browser coverage of Session behavior through the built SPA and app service."""

import asyncio
from collections.abc import AsyncIterator

import pytest
import pytest_bazel
from playwright.async_api import Page, expect

from agentplane.app.browser.session_browser_helpers import recording_requests, side_reads
from agentplane.app.browser.session_browser_navigation_helpers import Navigation, _seed_navigation_sessions
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_source import ENVIRONMENT, SESSION, ReplicationSource
from agentplane.app.testing.session_browser import (
    BrowserApp,
    SessionBrowser,
    create_browser_session,
    freeze_page_clock,
    message_composer,
    show_fixed_environment_id,
)
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.frontend.sessions.testing.history_interactions import expect_projected_cursor
from agentplane.history_service.testing.history import History
from agentplane.proto import event_pb2
from testing.frontend_visual.capture import VisualPage


async def test_archived_session_page_survives_deleted_environment_and_reload(
    review_view: VisualPage,
    browser_app: BrowserApp,
    store: SessionHTTP,
    event_logs: SessionHistory,
    history: History,
    session_source: ReplicationSource,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    page = review_view.page
    session_id = await event_logs.seed(ENVIRONMENT, SESSION)
    await create_browser_session(session_dispatcher, session_id, session_source, environment)
    await history.set_attached(session_id, session_source.attached)
    await history.record(session_id, session_source.entries)
    # Dispatcher records why the Session failed as whichever it sees first: the deletion, or a delivery
    # attempt against what remains. Stopped across the deletion, it sees that first.
    await gateway_service.restart(while_stopped=environment.remove_environment)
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
        await freeze_page_clock(page)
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
        await show_fixed_environment_id(page, environment)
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


async def test_browser_replays_streams_and_reloads_one_exact_session(
    session_browser: SessionBrowser, environment: EnvironmentCluster
) -> None:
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
    (session,) = await session_browser.store.list_sessions(environment_uid=environment.uid)
    assert await session_browser.event_logs.events(session.id, limit=100) == source.entries


if __name__ == "__main__":
    pytest_bazel.main()
