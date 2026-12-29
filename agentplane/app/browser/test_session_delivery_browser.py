"""Real-browser coverage of Session behavior through the built SPA and app service."""

import asyncio
import json
import re
from collections.abc import AsyncIterator, Callable
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from uuid import UUID

import grpc
import pytest
import pytest_bazel
from google.protobuf import json_format
from playwright.async_api import APIResponse, Page, Request, Route, expect

from agentplane.app.api import app_service_pb2
from agentplane.app.browser.session_browser_helpers import (
    HISTORY,
    cache_probe,
    click_evidence,
    follows,
    recording_requests,
    route_once,
    wait_for_async_function,
    wait_until_cached,
)
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.history_requests import window_read
from agentplane.app.testing.replication_source import ENVIRONMENT
from agentplane.app.testing.session_browser import SessionBrowser, append_items, message_composer
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.frontend.sessions.testing.history_interactions import expect_history_bottom, expect_projected_cursor
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import command_pb2, event_log_pb2, event_pb2
from agentplane.testing.retry import assertion_attempts
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import DESKTOP, MOBILE


DISPATCHER = "**/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcherService/"


def dispatched_command_id(body: bytes) -> str:
    return session_dispatcher_pb2.SubmitInputResponse.FromString(body).dispatch.command_id


async def expect_archived_events(
    event_logs: SessionHistory, session_id: UUID, expected: list[event_log_pb2.EventEntry]
) -> list[event_log_pb2.EventEntry]:
    async with asyncio.timeout(15):
        while True:
            events = await event_logs.events(session_id, limit=100)
            if events == expected:
                return events
            await asyncio.sleep(0.01)


def _posted_input(request: Request) -> command_pb2.Command:
    assert request.post_data_buffer is not None
    body = session_dispatcher_pb2.SubmitInputRequest.FromString(request.post_data_buffer)
    assert body.session_id
    return command_pb2.Command(command_id=body.command_id, submit_input=command_pb2.SubmitInput(text=body.text))


async def expect_input_confirmed(page: Page) -> None:
    """Every input bubble is the confirmed message, none still local, pending, failed or no-op."""
    await expect(page.locator('.transcript-user-bubble:not([data-message-phase="confirmed"])')).to_have_count(0)


async def expect_pending_message_bubble(page: Page, text: str) -> None:
    """A submitInput command the server has admitted and is still working on renders inline as the
    same bubble a confirmed message gets, marked pending (italic) until the harness effects it."""
    bubble = page.locator(".transcript-user-bubble")
    await expect(bubble.locator(".transcript-verbatim")).to_have_text(text)
    await expect(bubble).to_have_css("font-style", "italic")


@asynccontextmanager
async def held_submit_reply(page: Page) -> AsyncIterator[tuple[asyncio.Queue[APIResponse], asyncio.Event]]:
    """Commit the submission upstream and withhold its reply until the test drops it."""
    replies: asyncio.Queue[APIResponse] = asyncio.Queue()
    drop_reply = asyncio.Event()
    reply_started = asyncio.Event()
    reply_finished = asyncio.Event()

    async def hold_reply(route: Route) -> None:
        # This is the runner's durable receipt. Only delivery to this browser is withheld;
        # independent app archival and the session's History stream continue.
        reply_started.set()
        try:
            replies.put_nowait(await route.fetch())
            await drop_reply.wait()
            await route.abort()
        finally:
            reply_finished.set()

    await route_once(page, DISPATCHER + "SubmitInput", hold_reply)
    try:
        yield replies, drop_reply
    finally:
        drop_reply.set()
        if reply_started.is_set():
            async with asyncio.timeout(15):
                await reply_finished.wait()
        await page.unroute_all(behavior="wait")


async def expand_item_evidence(page: Page) -> None:
    await click_evidence(page.locator('[data-session-anchor="3"]'))


@pytest.fixture
async def review_session_browser(
    review_view: VisualPage, open_session_browser: Callable[[Page], AbstractAsyncContextManager[SessionBrowser]]
) -> AsyncIterator[SessionBrowser]:
    # The wrapper exists before the shared session logs in or navigates.
    async with open_session_browser(review_view.page) as browser:
        yield browser


@pytest.mark.parametrize(("viewport", "raw"), [(DESKTOP, False), (MOBILE, True)], ids=["desktop-normal", "phone-raw"])
async def test_failed_turn_preserves_confirmed_input_and_allows_another_turn(
    session_browser: SessionBrowser, raw: bool, request: pytest.FixtureRequest
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    if raw:
        await expand_item_evidence(page)
    composer = message_composer(page)
    await composer.fill("Test input confirmed before a model error")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    source.confirm_input(command, message_id="test-error-input")
    partial = "".join(f"\n\nTest partial paragraph {number}" for number in range(30))
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=partial)))
    await expect(page.get_by_text("Test partial paragraph 29", exact=True)).to_have_count(1)
    await expect_history_bottom(page)
    diagnostic = "Test model request failed: HTTP 429\n<img src=x onerror=\"throw new Error('unsafe diagnostic')\">"
    native = source.append(
        event_pb2.Event(
            native=event_pb2.Native(
                direction=event_pb2.DIRECTION_FROM_HARNESS, line=json.dumps({"type": "error", "message": diagnostic})
            )
        )
    )
    source.attached.active_turn_id = ""
    failed = source.append(
        event_pb2.Event(
            source_sequences=[native.cursor],
            turn_completed=event_pb2.TurnCompleted(
                turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_FAILED, error=diagnostic
            ),
        )
    )
    await expect_projected_cursor(page, failed.cursor)
    # The label leads the diagnostic in one paragraph, so the alert is what holds the diagnostic's text.
    error_text = page.get_by_role("alert").filter(has_text=diagnostic)
    await expect(error_text).to_have_count(1)
    await expect(error_text).to_be_in_viewport()
    await expect_history_bottom(page)
    await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(command.submit_input.text)
    await expect_input_confirmed(page)
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)
    await expect(page.get_by_role("img", name="Streaming", exact=True)).to_have_count(0)
    await expect(page.get_by_role("img", name="Incomplete", exact=True)).to_have_count(1)
    await expect(composer).to_be_enabled()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    await expect(page.locator('img[src="x"]')).to_have_count(0)
    await page.screenshot(path=undeclared_outputs_dir() / f"{request.node.name}-failed.png")

    await page.reload()
    await expect(error_text).to_be_in_viewport()
    await expect(page.get_by_text("Test partial paragraph 29", exact=True)).to_have_count(1)
    await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(command.submit_input.text)
    await expect_input_confirmed(page)
    if raw:
        (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
        await expect_archived_events(session_browser.event_logs, session.id, source.entries)
        lifecycle = page.locator(f'[data-session-anchor="{failed.cursor}"]')
        await click_evidence(lifecycle)
        raw_frames = lifecycle.locator(".ui-disclosure-summary", has_text=f"Observation {failed.cursor} raw frames")
        await raw_frames.click()
        frames_panel = raw_frames.locator("xpath=../..").locator(".ui-disclosure-panel")
        # CodeBlock mounts its editor only near the viewport, replacing its placeholder when it does.
        # The mobile disclosure can open below the visible region after reload, so scroll the panel
        # into view -- the placeholder is never the target, as it can be swapped out mid-action.
        await frames_panel.scroll_into_view_if_needed()
        frame = frames_panel.locator(".ui-code-block")
        await expect(frame).to_contain_text("unsafe diagnostic")
        assert json_format.Parse(await frame.inner_text(), event_log_pb2.EventEntry()) == native
        await click_evidence(lifecycle)

    await composer.fill("Test distinct input after the failed turn")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        following = await source.runner.commands.get()
    assert following.command_id != command.command_id
    assert following.submit_input.text == "Test distinct input after the failed turn"
    source.append(event_pb2.Event(turn_started=event_pb2.TurnStarted(turn_id="test-following-turn")))
    source.confirm_input(following, message_id="test-following-input", turn_id="test-following-turn")
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-following-reply", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    source.append(
        event_pb2.Event(
            item_completed=event_pb2.ItemCompleted(item_id="test-following-reply", text="Test later successful reply")
        )
    )
    source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(
                turn_id="test-following-turn", status=event_pb2.TURN_STATUS_COMPLETED
            )
        )
    )
    await expect(page.get_by_text("Turn completed", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Turn failed", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Test later successful reply", exact=True)).to_have_count(1)
    await expect(error_text).to_have_count(1)
    await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(
        [command.submit_input.text, following.submit_input.text]
    )
    await expect_input_confirmed(page)
    assert source.runner.commands.empty()
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    archived = await session_browser.event_logs.events(session.id, limit=100)
    assert archived == source.entries
    assert [entry.event.command_admitted.command for entry in archived if entry.event.HasField("command_admitted")] == [
        command,
        following,
    ]


@pytest.mark.parametrize("outcome", ["failed", "noop"])
async def test_settled_command_reason_survives_leaving_the_tail_and_reload(
    session_browser: SessionBrowser, outcome: str
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    submitted = "Test input whose outcome must remain visible"
    composer = message_composer(page)
    await composer.fill(submitted)
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    reason = f"Test command {outcome} after admission"
    if outcome == "failed":
        source.append(
            event_pb2.Event(command_failed=event_pb2.CommandFailed(command_id=command.command_id, reason=reason))
        )
    else:
        source.append(event_pb2.Event(command_noop=event_pb2.CommandNoop(command_id=command.command_id, reason=reason)))
    for index in range(40):
        item_id = f"after-command-{index}"
        source.append(
            event_pb2.Event(
                item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
            )
        )
        source.append(
            event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id=item_id, text=f"After command {index}"))
        )
    await expect_projected_cursor(page, source.entries[-1].cursor)
    row = page.locator(f'[data-command-id="{command.command_id}"]')
    label = "Execution failed" if outcome == "failed" else "No-op"
    details_button = row.get_by_role("button", name=f"{label} · delivery details")
    details = page.get_by_role("dialog", name="Delivery details")

    async def open_retained_reason() -> None:
        # Reload returns before the session and its dispatch watch have restored the command.
        await row.get_by_text(submitted, exact=True).wait_for(state="visible")
        await expect(row).to_have_count(1)
        await expect(row.locator(".transcript-user-bubble")).to_have_attribute("data-message-phase", outcome)
        await details_button.press("Enter")
        await expect(details.get_by_text(reason, exact=True)).to_be_visible()

    await open_retained_reason()
    await page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    await page.reload()
    await open_retained_reason()
    await page.screenshot(path=undeclared_outputs_dir() / f"command-{outcome}-retained.png")
    await page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    # Escape can reach the trigger before the popover's focus trap takes focus; force that order.
    await details_button.evaluate("trigger => window.__sessionPage.escapeAsDropdownMounts(trigger)")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    assert source.runner.commands.empty()


@pytest.mark.parametrize(
    ("viewport", "viewport_name"), [(DESKTOP, "desktop"), (MOBILE, "phone")], ids=["desktop", "phone"]
)
async def test_browser_sends_a_command_and_transitions_its_message_to_confirmed_input(
    review_session_browser: SessionBrowser, review_view: VisualPage, viewport_name: str
) -> None:
    session_browser = review_session_browser
    page, source = session_browser.page, session_browser.source
    uuid_namespace = {"desktop": "83", "phone": "84"}[viewport_name]
    # Composer draft revisions are command IDs, so pin its writer UUID sequence before mounting.
    await page.add_init_script(
        """(() => {
            const uuidNamespace = __UUID_NAMESPACE__;
            const sequenceKey = `agentplane-test-session-browser-uuid-sequence:${uuidNamespace}`;
            let nextId = Number(sessionStorage.getItem(sequenceKey) ?? "1");
            const originalNow = Date.now.bind(Date);
            Date.now = () => {
                const fixedNow = document.documentElement?.dataset.testNowMs;
                return fixedNow === undefined ? originalNow() : Number(fixedNow);
            };
            Object.defineProperty(Crypto.prototype, "randomUUID", {
                configurable: true,
                writable: true,
                value: () => {
                    const id =
                        `${uuidNamespace}${String(nextId).padStart(6, "0")}-0000-4000-8000-` +
                        String(nextId).padStart(12, "0");
                    nextId += 1;
                    sessionStorage.setItem(sequenceKey, String(nextId));
                    return id;
                },
            });
        })();""".replace("__UUID_NAMESPACE__", json.dumps(uuid_namespace))
    )
    await page.reload()
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    composer = message_composer(page)
    await composer.fill("Test input from the real browser")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    # The first revision of a composer writer drawn from the pinned sequence. Which draw it is depends
    # on what ran before the session page mounted, which loads on demand.
    assert re.fullmatch(rf"{uuid_namespace}\d{{6}}-0000-8000-8000-000000000000", command.command_id)
    assert command.HasField("submit_input")
    assert command.submit_input.text == "Test input from the real browser"
    await expect_pending_message_bubble(page, command.submit_input.text)
    source.confirm_input(command, message_id="test-confirmed-message")
    await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(command.submit_input.text)
    await expect(page.locator('.transcript-user-bubble[data-message-phase="pending"]')).to_have_count(0)
    await expect(composer).to_have_value("")
    await page.reload()
    await page.get_by_role("button", name="More", exact=True).click()
    procedure = DISPATCHER + "ListSessionDispatches"
    async with page.expect_response(procedure) as listing:
        await page.get_by_role("menuitem", name="Delivery history", exact=True).click()
    response = await listing.value
    assert response.ok
    assert response.request.method == "POST"
    assert response.request.headers["content-type"] == "application/proto"
    assert response.headers["content-type"] == "application/proto"
    history = page.get_by_role("dialog", name="Delivery history")
    await expect(history.get_by_text(command.command_id, exact=True)).to_be_visible()

    receipt_time = history.locator(f'[data-receipt-id="{command.command_id}"] time')
    updated_at = await receipt_time.get_attribute("datetime")
    assert updated_at is not None
    # Keep the live receipt timestamp and stabilize only the viewer clock used for its relative label.
    await page.evaluate(
        "updatedAt => { document.documentElement.dataset.testNowMs = String(Date.parse(updatedAt) + 12_000); }",
        updated_at,
    )
    await page.keyboard.press("Escape")
    await expect(history).to_have_count(0)
    await page.get_by_role("button", name="More", exact=True).click()
    async with page.expect_response(procedure) as listing:
        await page.get_by_role("menuitem", name="Delivery history", exact=True).click()
    response = await listing.value
    assert response.ok
    await expect(receipt_time).to_have_text("12 s ago")

    async with page.expect_response(DISPATCHER + "GetDispatch") as read:
        await history.get_by_role("button", name="Show original command").click()
    assert (await read.value).ok
    await expect(history.get_by_text(command.submit_input.text, exact=True)).to_be_visible()
    await review_view.capture(label=f"Retained command after reload on {viewport_name}")
    assert source.runner.commands.empty()


@pytest.mark.parametrize(
    ("viewport", "viewport_name"), [(DESKTOP, "desktop"), (MOBILE, "phone")], ids=["desktop", "phone"]
)
async def test_transferred_commands_show_unknown_and_queued_delivery_after_reload(
    gateway_service: DispatcherProcess,
    review_session_browser: SessionBrowser,
    review_view: VisualPage,
    viewport_name: str,
    environment: EnvironmentCluster,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    session_browser = review_session_browser
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    attempted: asyncio.Queue[str] = asyncio.Queue()
    release = asyncio.Event()
    admit = source.runner.admit

    async def hold(command: command_pb2.Command, context: grpc.aio.ServicerContext) -> event_log_pb2.EventEntry:
        attempted.put_nowait(command.command_id)
        await release.wait()
        return await admit(command, context)

    monkeypatch.setattr(source.runner, "admit", hold)
    try:
        ids = []
        originals = ("Admission in flight during deletion", "Still queued during deletion")
        composer = message_composer(page)
        send = page.get_by_role("button", name="Send", exact=True)
        for text in originals:
            await composer.fill(text)
            async with page.expect_response(DISPATCHER + "SubmitInput") as sent:
                await send.click()
            await expect(composer).to_have_value("")
            receipt = await sent.value
            assert receipt.ok
            ids.append(dispatched_command_id(await receipt.body()))
        async with asyncio.timeout(15):
            assert await attempted.get() == ids[0]
        # No History event or admission has confirmed either command. Only protected Dispatcher originals can own them.
        await wait_for_async_function(
            page,
            """async ([session, ids]) => {
                const db = await new Promise((resolve, reject) => {
                    const open = indexedDB.open("agentplane-command-recovery");
                    open.onsuccess = () => resolve(open.result);
                    open.onerror = () => reject(open.error);
                });
                try {
                    const tables = ["pending_commands", "input_echoes"];
                    const tx = db.transaction(tables);
                    const counts = await Promise.all(tables.flatMap(table => ids.map(id =>
                        new Promise((resolve, reject) => {
                            const req = tx.objectStore(table).count([session, id]);
                            req.onsuccess = () => resolve(req.result);
                            req.onerror = () => reject(req.error);
                        })
                    )));
                    return counts.every(n => n === 0);
                } finally { db.close(); }
            }""",
            [str(session.id), ids],
        )
        # Restart across deletion so Dispatcher sees the removed Environment before it
        # can attempt delivery against an incarnation that is still stopping.
        await gateway_service.restart(while_stopped=environment.remove_environment)
        await page.reload()
        for command_id, original in zip(ids, originals, strict=True):
            row = page.locator(f'[data-command-id="{command_id}"]')
            # The dispatch watch can restore a placeholder before the receipt supplies the original input.
            await row.get_by_text(original, exact=True).wait_for(state="visible")
            await expect(row).to_have_count(1)
            dismiss = row.get_by_role("button", name=f"Dismiss delivery issue for command {command_id}")
            if command_id == ids[0]:
                await expect(row.get_by_role("button", name="Outcome unknown · delivery details")).to_be_visible()
                await expect(dismiss).to_be_visible()
            else:
                await expect(
                    row.get_by_role("status", name="Queued in Dispatcher · waiting for runner")
                ).to_be_visible()
                await expect(dismiss).to_have_count(0)
        # The command rows can arrive before App has retired the corresponding drafts, and
        # the picker can be empty before its first list has loaded. Check the saved revisions.
        request = app_service_pb2.ListDraftsRequest(
            attachment=app_service_pb2.DraftAttachment(session_id=str(session.id))
        )
        async for attempt in assertion_attempts(timeout=30, interval=0.25, reraise=True):
            with attempt:
                listing = await rpc(session_browser.store.http, "app", "ListDrafts", request)
                listing.raise_for_status()
                drafts = json_format.ParseDict(listing.json(), app_service_pb2.ListDraftsResponse())
                remaining = {draft.revision_id for draft in drafts.drafts}.intersection(ids)
                assert not remaining, f"Sent inputs still have saved drafts: {remaining}"
        # The draft count can clear before the local store's last write settles. Allow its sync hint
        # while still requiring that no other unsent drafts remain in the picker.
        await page.get_by_role(
            "button", name=re.compile(r"^Drafts(?:: Saved on this device · waiting to sync)?$")
        ).wait_for(state="visible")
        await review_view.capture(label=f"Transferred command delivery after reload on {viewport_name}")
        assert attempted.empty()
        assert source.runner.commands.empty()
    finally:
        release.set()


async def test_reload_redelivers_an_unsaved_command_with_its_original_identity(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    intercepted: asyncio.Queue[Request] = asyncio.Queue()

    async def lose_request(route: Route) -> None:
        intercepted.put_nowait(route.request)
        await route.abort()

    await route_once(page, DISPATCHER + "SubmitInput", lose_request)
    await message_composer(page).fill("Test input retained across an unsent request")
    # History can render before the session accepts commands. Clicking waits for Send to be enabled.
    await page.get_by_role("button", name="Send", exact=True).click()
    async with asyncio.timeout(15):
        original = await intercepted.get()
    assert original.post_data_buffer is not None
    command = _posted_input(original)
    assert command.command_id
    assert command.submit_input.text == "Test input retained across an unsent request"
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_be_enabled()
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    assert await session_browser.event_logs.last_cursor(session.id) == 4

    async with page.expect_request(original.url) as redelivered:
        await page.reload()
    redelivery = await redelivered.value
    assert redelivery.post_data_buffer is not None
    assert _posted_input(redelivery) == command
    assert redelivery.post_data_buffer == original.post_data_buffer
    async with asyncio.timeout(15):
        assert await source.runner.commands.get() == command
    await expect_pending_message_bubble(page, command.submit_input.text)
    await expect(page.locator('[data-stage="local"]')).to_have_count(0)
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)
    # The command receipt can arrive before its admission event is replicated into the app.
    await expect_projected_cursor(page, source.entries[-1].cursor)
    admissions = [
        entry.event.command_admitted.command
        for entry in await session_browser.event_logs.events(session.id, limit=100)
        if entry.event.HasField("command_admitted")
    ]
    assert admissions == [command]


async def test_streamed_admission_survives_a_lost_http_reply_and_reload(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    async with held_submit_reply(page) as (replies, drop_reply):
        composer = message_composer(page)
        await composer.fill("Test input saved without its HTTP reply")
        await composer.press("Enter")
        async with asyncio.timeout(15):
            response = await replies.get()
            command = await source.runner.commands.get()
        assert response.status == 200
        assert dispatched_command_id(await response.body()) == command.command_id
        (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
        await expect_pending_message_bubble(page, command.submit_input.text)
        archived = await expect_archived_events(session_browser.event_logs, session.id, source.entries)
        (admission,) = (entry for entry in archived if entry.event.command_admitted.command == command)

        async with page.expect_event("requestfailed", predicate=lambda request: request.url == response.url):
            drop_reply.set()
        await expect_pending_message_bubble(page, command.submit_input.text)
        await expect(page.locator('[data-stage="local"]')).to_have_count(0)
        await page.reload()
        # Document load can finish before the new Session projection includes the admission.
        await expect_projected_cursor(page, admission.cursor)
        await expect_pending_message_bubble(page, command.submit_input.text)
        await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)


async def test_lost_runner_receipt_reconciles_from_session_without_retry(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    receipts: asyncio.Queue[APIResponse] = asyncio.Queue()

    async def lose_receipt(route: Route) -> None:
        receipt = await route.fetch()
        receipts.put_nowait(receipt)
        await route.fulfill(status=504, content_type="application/json", body='{"detail":"outcome uncertain"}')

    await route_once(page, DISPATCHER + "SubmitInput", lose_receipt)
    composer = message_composer(page)
    await composer.fill("Test late admission from feed")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        receipt = await receipts.get()
        original = await source.runner.commands.get()
    assert receipt.status == 200
    assert dispatched_command_id(await receipt.body()) == original.command_id
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    archived = await expect_archived_events(session_browser.event_logs, session.id, source.entries)
    (admission,) = (entry for entry in archived if entry.event.command_admitted.command == original)
    await expect_pending_message_bubble(page, original.submit_input.text)
    await expect(page.locator('[data-stage="unconfirmed"]')).to_have_count(0)
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)
    await page.reload()
    await expect_projected_cursor(page, admission.cursor)
    await expect_pending_message_bubble(page, original.submit_input.text)
    assert source.runner.commands.empty()


async def test_unconfirmed_command_retries_with_same_identity_then_reconciles(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    requests: asyncio.Queue[command_pb2.Command] = asyncio.Queue()
    submitted_bodies: list[bytes] = []

    async def lose_receipt(route: Route) -> None:
        assert route.request.post_data_buffer is not None
        submitted_bodies.append(route.request.post_data_buffer)
        requests.put_nowait(_posted_input(route.request))
        await route.fulfill(status=504, content_type="application/json", body='{"detail":"outcome uncertain"}')

    await route_once(page, DISPATCHER + "SubmitInput", lose_receipt)
    try:
        composer = message_composer(page)
        await composer.fill("Test uncertain admission")
        await composer.press("Enter")
        async with asyncio.timeout(15):
            original = await requests.get()
        assert source.runner.commands.empty(), "the scripted 504 must not reach the runner"

        bubble = page.locator(f'[data-command-id="{original.command_id}"]')
        await expect(bubble.locator('[data-stage="unconfirmed"]')).to_be_visible()
        await expect(bubble.locator('[data-stage="failed"]')).to_have_count(0)
        await expect(bubble.get_by_role("button", name="Retry", exact=True)).to_be_visible()

        async with page.expect_request(DISPATCHER + "SubmitInput") as retried:
            await bubble.get_by_role("button", name="Retry", exact=True).click()
        retry = await retried.value
        assert retry.post_data_buffer is not None
        assert _posted_input(retry) == original
        assert retry.post_data_buffer == submitted_bodies[0]
        async with asyncio.timeout(15):
            assert await source.runner.commands.get() == original
        await expect_pending_message_bubble(page, original.submit_input.text)
        (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
        archived = await expect_archived_events(session_browser.event_logs, session.id, source.entries)
        assert any(
            entry.event.HasField("command_admitted") and entry.event.command_admitted.command == original
            for entry in archived
        )
        await expect(bubble.locator('[data-stage="unconfirmed"]')).to_have_count(0)
    finally:
        await page.unroute_all(behavior="wait")


@pytest.mark.parametrize("replay_after", [4])
async def test_unobserved_committed_admission_reconciles_once_after_reload(session_browser: SessionBrowser) -> None:
    page, source, app = session_browser.page, session_browser.source, session_browser.app
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()

    # This case exercises the individual recovery lookup. The independent ownership
    # observer can otherwise recover the batch receipt before the conversation mounts.
    async def unavailable_batch(route: Route) -> None:
        await route.fulfill(status=503)

    await page.route(DISPATCHER + "BatchGetDispatches", unavailable_batch)
    async with held_submit_reply(page) as (replies, drop_reply):
        composer = message_composer(page)
        await composer.fill("Test input whose admission neither browser channel observed")
        await composer.press("Enter")
        async with asyncio.timeout(15):
            response = await replies.get()
            command = await source.runner.commands.get()
            assert (await app.replay_held()).cursor >= 5
        assert response.status == 200
        assert dispatched_command_id(await response.body()) == command.command_id
        admission = source.entries[4]
        assert admission.event.command_admitted.command == command
        (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
        assert await session_browser.event_logs.events(session.id, limit=100) == source.entries

        async with page.expect_event("requestfailed", predicate=lambda request: request.url == response.url):
            drop_reply.set()
        pending = page.get_by_role("region", name="Input messages")
        await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
        # The committed receipt is lost, and replay is held, so reload must recover the same command
        # from Dispatcher.
        await expect(pending.locator('[data-stage="unconfirmed"]')).to_be_visible()
        await expect(page.locator('.transcript-user-bubble[data-message-phase="local"]')).to_have_count(1)
        # The reload shows the session from the Events this browser saved, up to the held admission.
        await page.add_script_tag(path=cache_probe())
        await wait_until_cached(page, str(session.id), admission.cursor - 1)

        # Reload reads the durable Dispatch while History replay is still held.
        async with page.expect_response(DISPATCHER + "GetDispatch") as checked:
            await page.reload()
        receipt = await checked.value
        assert receipt.status == 200
        assert session_dispatcher_pb2.GetDispatchResponse.FromString(await receipt.body()).dispatch.command == command
        async with asyncio.timeout(15):
            assert (await app.replay_held()).cursor >= 5
        await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
        await expect(pending.get_by_text(command.submit_input.text, exact=True)).to_be_visible()
        await expect(pending.locator('[data-stage="admitted"]')).to_be_visible()
        await expect(page.locator("[data-session-catchup]")).to_be_attached()
        assert source.runner.commands.empty(), "reload must not manufacture a second command"

        app.release_replay()
        await expect_pending_message_bubble(page, command.submit_input.text)
        await expect(pending).to_have_count(0)
        await expect(pending.locator('[data-stage="local"]')).to_have_count(0)
        await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)
        source.confirm_input(command, message_id="test-input-recovered-from-unobserved-admission")
        await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(
            command.submit_input.text
        )
        await expect(pending).to_have_count(0)
        assert source.runner.commands.empty(), "the runner must receive the Command once"
        archived = await expect_archived_events(session_browser.event_logs, session.id, source.entries)
        assert [entry for entry in archived if entry.event.HasField("command_admitted")] == [admission]


@pytest.mark.parametrize("replay_after", [4])
async def test_http_admission_ahead_of_replay_does_not_skip_earlier_events(session_browser: SessionBrowser) -> None:
    page, source, app = session_browser.page, session_browser.source, session_browser.app
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    for text in (" and preceding delta A", " and preceding delta B"):
        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=text)))
    async with asyncio.timeout(15):
        assert (await app.replay_held()).cursor >= 5

    composer = message_composer(page)
    await composer.fill("Test input admitted ahead of the browser prefix")
    async with page.expect_response(lambda response: response.url.endswith("/SubmitInput")) as replied:
        await composer.press("Enter")
    response = await replied.value
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    assert response.status == 200
    assert dispatched_command_id(await response.body()) == command.command_id
    assert source.entries[6].event.command_admitted.command == command
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    await expect_archived_events(session_browser.event_logs, session.id, source.entries)

    pending = page.get_by_role("region", name="Input messages")
    await expect(pending.locator('[data-stage="admitted"]')).to_be_visible()
    await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()

    app.release_replay()
    await expect(
        page.get_by_text("Test retained prefix and preceding delta A and preceding delta B", exact=True)
    ).to_have_count(1)
    await expect_pending_message_bubble(page, command.submit_input.text)
    source.confirm_input(command, message_id="test-input-after-replay-catch-up")
    await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(command.submit_input.text)
    await expect(pending).to_have_count(0)
    assert source.runner.commands.empty()
    await expect_archived_events(session_browser.event_logs, session.id, source.entries)


@pytest.mark.parametrize("replay_after", [4 + 13 * 22])
async def test_lost_submission_recovers_once_across_tabs(session_browser: SessionBrowser) -> None:
    page, source, app = session_browser.page, session_browser.source, session_browser.app
    # Each ten-message turn adds 22 events. Block the follow just after the seeded history.
    latest = append_items(session_browser, "cross-tab", range(130))
    await session_browser.start_replay()
    submissions: list[Request] = []

    def record(request: Request) -> None:
        if request.url.endswith("/SubmitInput"):
            submissions.append(request)

    page.context.on("request", record)
    second = await page.context.new_page()
    try:
        async with held_submit_reply(page) as (replies, drop_reply):
            composer = message_composer(page)
            await composer.fill("Recover this submission across tabs")
            await composer.press("Enter")
            async with asyncio.timeout(15):
                response = await replies.get()
                command = await source.runner.commands.get()
                assert (await app.replay_held()).cursor > latest.cursor
            assert dispatched_command_id(await response.body()) == command.command_id
            drop_reply.set()
            await expect(page.locator('[data-stage="unconfirmed"]')).to_be_visible()

        # Open a second tab while the first still waits for the admission in History.
        await second.goto(page.url)
        app.release_replay()
        await expect_pending_message_bubble(second, command.submit_input.text)
        source.confirm_input(command, message_id="recovered", turn_id=source.attached.active_turn_id)
        for tab in (second, page):
            await tab.bring_to_front()
            await expect(tab.get_by_role("region", name="Input messages")).to_have_count(0)
            bubble = tab.locator(".transcript-user-bubble")
            await expect(bubble.locator(".transcript-verbatim")).to_have_text(command.submit_input.text)
            await expect(bubble).to_have_css("font-style", "normal")
        assert len(submissions) == 1
        assert source.runner.commands.empty()
    finally:
        page.context.remove_listener("request", record)
        await second.close()


@pytest.mark.parametrize("replay_after", [4])
async def test_history_reconnects_unconfirmed_command_without_reloading(session_browser: SessionBrowser) -> None:
    page, source, app = session_browser.page, session_browser.source, session_browser.app
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    document = await page.evaluate_handle("document")
    submissions: list[Request] = []

    def record_submission(request: Request) -> None:
        if request.url.endswith("/SubmitInput"):
            submissions.append(request)

    page.on("request", record_submission)
    try:
        async with held_submit_reply(page) as (replies, drop_reply):
            composer = message_composer(page)
            await composer.fill("Test input pending across a History reconnect")
            await composer.press("Enter")
            async with asyncio.timeout(15):
                response = await replies.get()
                command = await source.runner.commands.get()
                assert (await app.replay_held()).cursor >= 5
            assert response.status == 200
            assert dispatched_command_id(await response.body()) == command.command_id
            assert source.entries[4].event.command_admitted.command == command
            async with page.expect_event("requestfailed", predicate=lambda request: request.url == response.url):
                drop_reply.set()
            pending = page.get_by_role("region", name="Input messages")
            # The lost reply leaves the admission unconfirmed until the session's history shows it.
            await expect(pending.locator('[data-stage="unconfirmed"]')).to_be_visible()

            # Interrupt the stream. The window follows on from the last cursor it holds, without a
            # document reload.
            async with page.expect_request(
                lambda request: isinstance(window_read(request), history_service_pb2.FollowSessionRequest)
            ) as reconnecting:
                app.disconnect_replay()
                for text in (" and disconnected delta A", " and disconnected delta B"):
                    source.append(
                        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=text))
                    )
            continuation = window_read(await reconnecting.value)
            assert isinstance(continuation, history_service_pb2.FollowSessionRequest)
            assert continuation.after_cursor == 4
            async with asyncio.timeout(15):
                assert (await app.replay_held()).cursor >= 5
            assert await document.evaluate("original => original === document")
            await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
            await expect(pending.locator('[data-stage="unconfirmed"]')).to_be_visible()
            await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()

            app.release_replay()
            await expect(
                page.get_by_text("Test retained prefix and disconnected delta A and disconnected delta B", exact=True)
            ).to_have_count(1)
            await expect_pending_message_bubble(page, command.submit_input.text)
            source.confirm_input(command, message_id="test-input-after-history-reconnect")
            await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(
                command.submit_input.text
            )
            await expect(pending).to_have_count(0)
            assert await document.evaluate("original => original === document")
            assert len(submissions) == 1
            assert source.runner.commands.empty()
            (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
            await expect_archived_events(session_browser.event_logs, session.id, source.entries)
    finally:
        await document.dispose()


async def test_a_refused_stream_keeps_rows_and_follows_on_from_where_it_stopped(
    session_browser: SessionBrowser,
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    composer = message_composer(page)
    await composer.fill("Command retained across a refused stream")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    pending = page.get_by_role("region", name="Input messages")
    await expect_pending_message_bubble(page, command.submit_input.text)
    await expect_projected_cursor(page, source.entries[-1].cursor)
    through = source.entries[-1].cursor
    requests = recording_requests(page)
    refused = asyncio.Event()

    async def refuse(route: Route) -> None:
        # As a Connect server refuses a server stream: no message, and the error ending the stream.
        error = json.dumps({"error": {"code": "invalid_argument", "message": "test stream refused"}}).encode()
        await route.fulfill(
            status=200, content_type="application/connect+proto", body=b"\x02" + len(error).to_bytes(4) + error
        )
        refused.set()

    await route_once(page, HISTORY + "FollowSession", refuse)
    # Dropping the connection ends the live stream; the window's next stream is the one refused.
    await session_browser.ingress.drop_connections()
    async with asyncio.timeout(15):
        await refused.wait()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect_pending_message_bubble(page, command.submit_input.text)
    # No click recovers it: the window follows again, by itself, from the cursor it had read through.
    source.confirm_input(command, message_id="test-command-after-refused-stream")
    # The pending bubble matches the transcript locator too: wait until a stream after the refused one
    # delivered the confirmation.
    await expect_projected_cursor(page, source.entries[-1].cursor)
    await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(command.submit_input.text)
    await expect(pending).to_have_count(0)
    assert {following.after_cursor for following in follows(requests)} == {through}
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)


async def test_session_says_it_is_reconnecting_while_history_retries_a_dropped_connection(
    session_browser: SessionBrowser,
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    # The sidebar's first snapshot can arrive after the open session has rendered its retained prefix.
    await expect(page.locator("nav.agentplane-sidebar").get_by_text("Browser session", exact=True)).to_be_visible()
    # The open Session's History stream reports its outage separately from the Sessions list.
    # Both activity dots use the shared Sessions snapshot.
    indicator = page.get_by_role("img", name=re.compile(r"\bSession: reconnecting since "))
    await expect(indicator).to_have_count(0)

    marks = page.locator(".agentplane-session-status-mark")
    await expect(marks).to_have_count(2)
    last = await marks.first.get_attribute("aria-label")
    assert last

    await page.context.set_offline(True)
    await session_browser.ingress.drop_connections()
    await expect(indicator).to_be_visible(timeout=15_000)
    last_seen = page.get_by_role("img", name=f"Last seen: {last} · waiting for current Session activity", exact=True)
    await expect(last_seen).to_have_count(2)
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()

    await page.context.set_offline(False)
    await expect(indicator).to_have_count(0, timeout=35_000)
    await expect(last_seen).to_have_count(0)
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=" and reconnected")))
    await expect(page.get_by_text("Test retained prefix and reconnected", exact=True)).to_be_visible()


async def test_ahead_snapshot_is_not_a_session_view_or_effective_model(session_browser: SessionBrowser) -> None:
    page = session_browser.page
    await expect(page.get_by_role("status", name="Waiting for Session", exact=True)).to_be_attached()
    await expect(page.locator('[aria-label="Model"]:enabled')).to_have_count(0)
    composer = message_composer(page)
    await expect(composer).to_be_editable()
    await composer.fill("Draft while the session loads")
    await expect(page.get_by_role("button", name="Send", exact=True)).to_be_disabled()
    await expect(page.locator('[aria-label="Interrupt"]:enabled')).to_have_count(0)
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(0)
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    assert await session_browser.event_logs.last_cursor(session.id) == 0

    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect(page.get_by_role("status")).to_have_count(0)
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_have_value("Test Model Before")
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_enabled()
    await expect(composer).to_have_value("Draft while the session loads")
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_enabled()
    assert await session_browser.event_logs.events(session.id, limit=100) == session_browser.source.entries


async def test_an_unfoldable_suffix_stops_browser_without_replacing_verified_history(
    session_browser: SessionBrowser,
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_enabled()

    # An observation the fold does not model: retained, but the browser's fold stops before it.
    rejected = source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-unmodeled-item", kind=event_pb2.ITEM_KIND_UNSPECIFIED)
        )
    )

    await expect(page.get_by_role("alert")).to_contain_text(f"Rejected event {rejected.cursor}")
    await expect(page.get_by_role("alert")).to_contain_text("Showing verified history through event 4")
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_disabled()
    await expect(message_composer(page)).to_be_enabled()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    (session,) = await session_browser.store.list_sessions(environment=ENVIRONMENT)
    assert (await session_browser.event_logs.events(session.id, limit=100))[-1] == rejected


if __name__ == "__main__":
    pytest_bazel.main()
