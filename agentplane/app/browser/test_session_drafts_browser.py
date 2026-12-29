"""Real-browser coverage of Session behavior through the built SPA and app service."""

import re
from urllib.parse import urlsplit
from uuid import uuid4

import pytest_bazel
from playwright.async_api import Request, Response, expect

from agentplane.app.api import app_service_pb2
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.replication_source import ENVIRONMENT
from agentplane.app.testing.session_browser import SessionBrowser, message_composer
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.frontend.sessions.testing.history_interactions import expect_projected_cursor
from agentplane.proto import event_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


async def test_composer_drafts_fork_across_tabs_and_restore_offline(session_browser: SessionBrowser) -> None:
    page = session_browser.page
    await session_browser.start_replay()
    composer = message_composer(page)
    drafts = page.get_by_role("button", name=re.compile(r"^Drafts"))
    path = "**/upstream/app/agentplane.app.AppService/{ListDrafts,WriteDraft}"

    def saved(response: Response) -> bool:
        return response.request.method == "POST" and response.url.endswith("/WriteDraft") and response.ok

    await expect(drafts).to_be_visible()
    async with page.expect_response(saved):
        await composer.fill("Original draft from the first tab")

    # Leaving the composer makes its selected draft count. A fresh document gets the same
    # badge from the signed-in operator's summary, without opening the draft body.
    original_url = page.url
    sidebar = page.locator("nav.agentplane-sidebar")
    pencil = sidebar.get_by_role("img", name="Unsent draft", exact=True)
    await expect(pencil).to_have_count(0)
    await page.goto(original_url.split("#")[0] + "#/")
    await expect(pencil).to_be_visible()
    # An online return to this Session can restore this tab's selected revision even
    # when the server cannot answer. Sync still runs when the network recovers.
    await page.route(path, lambda route: route.abort())
    await page.goto(original_url)
    await expect(composer).to_have_value("Original draft from the first tab")
    await expect(pencil).to_have_count(0)
    await page.unroute(path)
    await page.goto(original_url.split("#")[0] + "#/")
    await page.reload()
    await expect(pencil).to_be_visible()
    await page.goto(original_url)
    await expect(composer).to_have_value("Original draft from the first tab")
    await expect(pencil).to_have_count(0)

    second = await page.context.new_page()
    listing_path = "**/upstream/app/agentplane.app.AppService/ListDrafts"
    try:
        # Like a reload, the new tab must verify the account before showing the saved draft.
        async with second.expect_response(listing_path) as listing:
            await second.goto(page.url)
        assert (await listing.value).ok
        second_composer = message_composer(second)
        second_drafts = second.get_by_role("button", name=re.compile(r"^Drafts"))
        await expect(second_drafts).to_have_accessible_name("Drafts (1)")
        await second_drafts.click()
        await second.get_by_role("menuitem", name=re.compile("Original draft")).click()
        await expect(second_composer).to_have_value("Original draft from the first tab")
        await expect(second_drafts).to_have_accessible_name("Drafts")

        # Tabs drain one shared queue of pending edits: either tab can send this one.
        async with page.context.expect_event("response", saved):
            await composer.fill("Online edit in the first tab")
        await expect(second_composer).to_have_value("Original draft from the first tab")

        await page.route(path, lambda route: route.abort())
        await second.route(path, lambda route: route.abort())
        await second_composer.fill("Independent")
        await second_composer.fill("Independent edit in the second tab")
        await expect(second_drafts).to_have_accessible_name(re.compile("Draft sync unavailable"))
        await drafts.click()
        await expect(page.get_by_role("menuitem", name=re.compile("Independent edit"))).to_be_visible()
        await expect(composer).to_have_value("Online edit in the first tab")
        await page.keyboard.press("Escape")
        await second.unroute(path)
        async with second.expect_response(saved) as synced:
            await second.evaluate("window.dispatchEvent(new Event('online'))")
        body = app_service_pb2.WriteDraftRequest.FromString((await synced.value).request.post_data_buffer or b"")
        assert body.HasField("sequence")
        assert body.text == "Independent edit in the second tab"
        await expect(second.get_by_text("Saved as a separate draft", exact=True)).to_be_visible()
        await expect(second_drafts).to_have_accessible_name("Drafts (1)")
        await expect(composer).to_have_value("Online edit in the first tab")

        # A fresh online document verifies the account before restoring the tab's selection.
        async with second.expect_response(listing_path) as listing:
            await second.reload()
        assert (await listing.value).ok
        await expect(second_composer).to_have_value("Independent edit in the second tab")
        await expect(second_drafts).to_have_accessible_name("Drafts (1)")
    finally:
        await second.close()


async def test_history_updates_do_not_reload_the_session_list(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.locator("nav.agentplane-sidebar").get_by_text("Browser session", exact=True)).to_be_visible()
    reads: list[str] = []

    def observe(request: Request) -> None:
        path = urlsplit(request.url).path
        if path in (
            "/upstream/app/agentplane.app.AppService/WatchSessionMetadata",
            "/upstream/history/agentplane.history_service.HistoryService/BatchGetSessionSummaries",
        ):
            reads.append(path)

    page.on("request", observe)
    text = "Test retained prefix"
    for suffix in (" first", " second", " third"):
        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=suffix)))
        text += suffix
        await expect(page.get_by_text(text, exact=True)).to_be_visible()
    assert reads == []
    page.remove_listener("request", observe)


async def test_sidebar_receives_rename_and_archive_from_another_app_replica(
    session_browser: SessionBrowser, store: SessionHTTP
) -> None:
    page = session_browser.page
    await session_browser.start_replay()
    sidebar = page.locator("nav.agentplane-sidebar")
    await expect(sidebar.get_by_text("Browser session", exact=True)).to_be_visible()
    requests = await page.requests()
    path = "/upstream/app/agentplane.app.AppService/WatchSessionMetadata"
    assert any(
        urlsplit(request.url).path == path
        and request.method == "POST"
        and request.headers.get("content-type") == "application/connect+proto"
        for request in requests
    ), "missing binary Connect request for WatchSessionMetadata"
    (session,) = await store.list_sessions(environment=ENVIRONMENT)
    await store.rename(session.id, "Test rename from another replica")
    await expect(sidebar.get_by_text("Test rename from another replica", exact=True)).to_be_visible()
    await expect(sidebar.get_by_text("Browser session", exact=True)).to_have_count(0)
    await expect(sidebar.get_by_role("img", name="Turn running", exact=True)).to_be_visible()
    session_browser.source.attached.active_turn_id = ""
    session_browser.source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_COMPLETED)
        )
    )
    await expect(sidebar.get_by_role("img", name="Harness attached · ready for input", exact=True)).to_be_visible()
    await expect(
        sidebar.get_by_role("button", name="Archive Test rename from another replica", exact=True)
    ).to_be_enabled()
    await store.archive(session.id)
    # The session is open, so the sidebar keeps its row, now offering to unarchive it, though the archived
    # filter is off.
    unarchive = sidebar.get_by_role("button", name="Unarchive Test rename from another replica", exact=True)
    await expect(unarchive).to_be_visible()
    filters = sidebar.get_by_role("button", name="Session filters")
    await filters.click()
    archived_switch = sidebar.get_by_role("region", name="Session filters").get_by_role(
        "switch", name="Show archived sessions", exact=True
    )
    await expect(archived_switch).to_be_visible()
    await expect(archived_switch).not_to_be_checked()
    await filters.click()
    await expect(page).to_have_url(f"{session_browser.ingress.url}/#/sessions/{session.id}")
    await page.screenshot(path=undeclared_outputs_dir() / "sidebar-replica-updates.png")


async def test_archive_closes_session_and_historical_sessions_keep_archive_state(
    session_browser: SessionBrowser, session_dispatcher: SessionDispatcherClient
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    session_id = source.session_id
    source.attached.active_turn_id = ""
    completed = source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_COMPLETED)
        )
    )
    await expect_projected_cursor(page, completed.cursor)

    sidebar = page.locator("nav.agentplane-sidebar")
    archive = sidebar.get_by_role("button", name="Archive Browser session", exact=True)
    await expect(archive).to_be_enabled()
    await archive.click()
    await expect(
        page.get_by_text(
            "Session archived. Showing retained Session history; sending and runtime controls are unavailable.",
            exact=True,
        )
    ).to_be_visible()
    response = await rpc(session_browser.store.http, "dispatcher", "GetSession", {"sessionId": str(session_id)})
    response.raise_for_status()
    session = response.json()["session"]
    assert session["status"]["archived"] is True
    assert session["status"]["admission"] == "ADMISSION_CLOSED"

    rejected = await rpc(
        session_browser.store.http,
        "dispatcher",
        "SubmitInput",
        {"sessionId": str(session_id), "commandId": str(uuid4()), "text": "Test archived input"},
    )
    assert rejected.status_code == 400, rejected.text
    reopen_while_archived = await rpc(
        session_browser.store.http, "dispatcher", "ReopenSession", {"sessionId": str(session_id)}
    )
    assert reopen_while_archived.status_code == 400, reopen_while_archived.text

    async with page.expect_response(
        lambda response: response.request.method == "POST" and response.url.endswith("/UnarchiveSession")
    ) as unarchive_response:
        await sidebar.get_by_role("button", name="Unarchive Browser session", exact=True).click()
    assert (await unarchive_response.value).status == 200
    session_response = await rpc(session_browser.store.http, "dispatcher", "GetSession", {"sessionId": str(session_id)})
    session_response.raise_for_status()
    session = session_response.json()["session"]
    assert session["status"].get("archived", False) is False
    assert session["status"]["admission"] == "ADMISSION_CLOSED"
    reopened = await rpc(session_browser.store.http, "dispatcher", "ReopenSession", {"sessionId": str(session_id)})
    assert reopened.status_code == 200, reopened.text
    session = reopened.json()["session"]
    assert session["status"].get("archived", False) is False
    assert session["status"]["admission"] == "ADMISSION_OPEN"

    historical_id = await session_browser.event_logs.seed(ENVIRONMENT, str(uuid4()))
    await session_browser.history.record(historical_id, source.entries, attached=source.attached)
    await session_browser.store.rename(historical_id, "Test historical session")
    archive_historical = await rpc(
        session_browser.store.http, "dispatcher", "ArchiveHistoricalSession", {"sessionId": str(historical_id)}
    )
    assert archive_historical.status_code == 200, archive_historical.text
    assert archive_historical.json()["session"] == {"sessionId": str(historical_id), "archived": True}

    sessions = await session_dispatcher.unary(
        session_dispatcher.stub.ListSessions, session_dispatcher_pb2.ListSessionsRequest(limit=100)
    )
    assert str(historical_id) not in {row.session_id for row in sessions.sessions}
    await expect(sidebar.get_by_role("button", name="Unarchive Test historical session", exact=True)).to_be_hidden()
    await page.goto(f"{session_browser.ingress.url}/#/sessions/{historical_id}")
    await expect(page.get_by_text("Historical transcript · read only", exact=True)).to_be_visible()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect(sidebar.get_by_role("button", name="Unarchive Test historical session", exact=True)).to_be_visible()
    async with page.expect_response(
        lambda response: response.request.method == "POST" and response.url.endswith("/UnarchiveHistoricalSession")
    ) as historical_unarchive_response:
        await sidebar.get_by_role("button", name="Unarchive Test historical session", exact=True).click()
    historical_unarchive = await historical_unarchive_response.value
    assert historical_unarchive.status == 200
    assert (
        session_dispatcher_pb2.UnarchiveHistoricalSessionResponse.FromString(
            await historical_unarchive.body()
        ).session.archived
        is False
    )

    historical_sessions = await session_dispatcher.unary(
        session_dispatcher.stub.ListHistoricalSessions, session_dispatcher_pb2.ListHistoricalSessionsRequest(limit=100)
    )
    historical = next(row for row in historical_sessions.sessions if row.session_id == str(historical_id))
    assert historical.archived is False
    assert await session_browser.event_logs.events(historical_id, limit=100) == source.entries


if __name__ == "__main__":
    pytest_bazel.main()
