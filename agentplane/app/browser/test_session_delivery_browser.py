"""Real-browser coverage of Session behavior through the built SPA and app service."""

import asyncio
import json
import re
from collections.abc import AsyncIterator, Callable
from contextlib import AbstractAsyncContextManager
from uuid import UUID

import grpc
import pytest
import pytest_bazel
from google.protobuf import json_format
from playwright.async_api import Page, expect

from agentplane.app.api import app_service_pb2
from agentplane.app.browser.session_browser_helpers import click_evidence, wait_for_async_function
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_source import ENVIRONMENT
from agentplane.app.testing.session_browser import SessionBrowser, message_composer
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.frontend.sessions.testing.history_interactions import expect_history_bottom, expect_projected_cursor
from agentplane.proto import command_pb2, event_log_pb2, event_pb2
from agentplane.testing.retry import assertion_attempts
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import MOBILE

DISPATCHER = "**/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcherService/"


def dispatched_command_id(body: bytes) -> str:
    return str(session_dispatcher_pb2.SubmitInputResponse.FromString(body).dispatch.command_id)


async def expect_archived_events(
    event_logs: SessionHistory, session_id: UUID, expected: list[event_log_pb2.EventEntry]
) -> list[event_log_pb2.EventEntry]:
    async with asyncio.timeout(15):
        while True:
            events = await event_logs.events(session_id, limit=100)
            if events == expected:
                return events
            await asyncio.sleep(0.01)


async def expect_input_confirmed(page: Page) -> None:
    """Every input bubble is the confirmed message, none still local, pending, failed or no-op."""
    await expect(page.locator('.transcript-user-bubble:not([data-message-phase="confirmed"])')).to_have_count(0)


async def expect_pending_message_bubble(page: Page, text: str) -> None:
    """A submitInput command the server has admitted and is still working on renders inline as the
    same bubble a confirmed message gets, marked pending (italic) until the harness effects it."""
    bubble = page.locator(".transcript-user-bubble")
    await expect(bubble.locator(".transcript-verbatim")).to_have_text(text)
    await expect(bubble).to_have_css("font-style", "italic")


async def expand_item_evidence(page: Page) -> None:
    await click_evidence(page.locator('[data-session-anchor="3"]'))


@pytest.fixture
async def review_session_browser(
    review_view: VisualPage, open_session_browser: Callable[[Page], AbstractAsyncContextManager[SessionBrowser]]
) -> AsyncIterator[SessionBrowser]:
    # The wrapper exists before the shared session logs in or navigates.
    async with open_session_browser(review_view.page) as browser:
        yield browser


@pytest.mark.parametrize("viewport", [MOBILE], ids=["phone-raw"])
async def test_failed_turn_preserves_confirmed_input_and_allows_another_turn(
    session_browser: SessionBrowser, request: pytest.FixtureRequest
) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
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


async def test_settled_command_reason_survives_leaving_the_tail_and_reload(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    submitted = "Test input whose outcome must remain visible"
    composer = message_composer(page)
    await composer.fill(submitted)
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    reason = "Test command failed after admission"
    source.append(event_pb2.Event(command_failed=event_pb2.CommandFailed(command_id=command.command_id, reason=reason)))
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
    details_button = row.get_by_role("button", name="Execution failed · delivery details")
    details = page.get_by_role("dialog", name="Delivery details")

    async def open_retained_reason() -> None:
        # Reload returns before the session and its dispatch watch have restored the command.
        await row.get_by_text(submitted, exact=True).wait_for(state="visible")
        await expect(row).to_have_count(1)
        await expect(row.locator(".transcript-user-bubble")).to_have_attribute("data-message-phase", "failed")
        await details_button.press("Enter")
        await expect(details.get_by_text(reason, exact=True)).to_be_visible()

    await open_retained_reason()
    await page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    await page.reload()
    await open_retained_reason()
    await page.screenshot(path=undeclared_outputs_dir() / "command-failed-retained.png")
    await page.keyboard.press("Escape")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    # Escape can reach the trigger before the popover's focus trap takes focus; force that order.
    await details_button.evaluate("trigger => window.__sessionPage.escapeAsDropdownMounts(trigger)")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    assert source.runner.commands.empty()


async def test_browser_sends_a_command_and_transitions_its_message_to_confirmed_input(
    review_session_browser: SessionBrowser, review_view: VisualPage
) -> None:
    session_browser = review_session_browser
    page, source = session_browser.page, session_browser.source
    uuid_namespace = "83"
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
    await review_view.capture(label="Retained command after reload")
    assert source.runner.commands.empty()


async def test_transferred_commands_show_unknown_and_queued_delivery_after_reload(
    gateway_service: DispatcherProcess,
    review_session_browser: SessionBrowser,
    review_view: VisualPage,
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
        await review_view.capture(label="Transferred command delivery after reload")
        assert attempted.empty()
        assert source.runner.commands.empty()
    finally:
        release.set()


if __name__ == "__main__":
    pytest_bazel.main()
