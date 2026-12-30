"""Real-browser coverage of Session behavior through the built SPA and app service."""

import asyncio
import json
import re
from collections.abc import AsyncIterator, Callable
from contextlib import AbstractAsyncContextManager
from pathlib import Path

import pytest
import pytest_bazel
from google.protobuf import json_format
from playwright.async_api import Page, Request, Route, expect

from agentplane.app.browser.session_browser_helpers import (
    HISTORY,
    body_reads,
    click_evidence,
    follows,
    reads_session,
    recording_requests,
)
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.history_requests import window_read
from agentplane.app.testing.replication_source import ENVIRONMENT, SESSION, ReplicationSource
from agentplane.app.testing.session_browser import (
    BrowserApp,
    SessionBrowser,
    create_browser_session,
    freeze_page_clock,
    message_composer,
    scripted_runner,
)
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.frontend.sessions.testing.history_interactions import expect_projected_cursor
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.proto import event_log_pb2, event_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.capture import VisualPage


async def open_debug_history(page: Page) -> None:
    """Debug history lives in the composer's overflow menu, not a standalone button."""
    await page.get_by_role("button", name="More", exact=True).click()
    await page.get_by_role("menuitem", name="Debug history", exact=True).click()


@pytest.fixture
async def review_session_browser(
    review_view: VisualPage, open_session_browser: Callable[[Page], AbstractAsyncContextManager[SessionBrowser]]
) -> AsyncIterator[SessionBrowser]:
    # The wrapper exists before the shared session logs in or navigates.
    async with open_session_browser(review_view.page) as browser:
        yield browser


async def test_projected_browser_streams_runner_events_and_loads_evidence_lazily(
    review_view: VisualPage,
    browser_app: BrowserApp,
    store: SessionHTTP,
    event_logs: SessionHistory,
    history: History,
    history_service: GoHistoryService,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    environment_control: EnvironmentControlClient,
    session_dispatcher: SessionDispatcherClient,
    tmp_path: Path,
) -> None:
    page = review_view.page
    source = ReplicationSource(environment_uid=environment.uid)
    source.attached.active_turn_id = "test-projected-turn"
    source.append(event_pb2.Event(harness_started=event_pb2.HarnessStarted(pid=123)))
    source.append(event_pb2.Event(turn_started=event_pb2.TurnStarted(turn_id="test-projected-turn")))
    first = source.append(
        event_pb2.Event(item_started=event_pb2.ItemStarted(item_id="first", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT))
    )
    native = source.append(
        event_pb2.Event(
            native=event_pb2.Native(
                direction=event_pb2.DIRECTION_FROM_HARNESS,
                line=json.dumps({"type": "test-text-delta", "text": "Projected browser prefix"}),
            )
        )
    )
    observed = source.append(
        event_pb2.Event(
            source_sequences=[native.cursor],
            text_delta=event_pb2.TextDelta(item_id="first", text="Projected browser prefix"),
        )
    )
    source.append(
        event_pb2.Event(item_started=event_pb2.ItemStarted(item_id="second", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT))
    )
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="second", text="A newer browser item")))
    reasoning = source.append(
        event_pb2.Event(item_started=event_pb2.ItemStarted(item_id="reasoning", kind=event_pb2.ITEM_KIND_REASONING))
    )
    reasoning_body = "On-demand reasoning **reaches** past one line. " * 12
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="reasoning", text=reasoning_body)))
    tool = source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(
                item_id="tool", kind=event_pb2.ITEM_KIND_TOOL_CALL, tool_name="test-tool"
            )
        )
    )
    source.append(event_pb2.Event(tool_arguments_delta=event_pb2.ToolArgumentsDelta(item_id="tool", partial_json="{")))
    requests = recording_requests(page)

    def urls() -> list[str]:
        return [request.url for request in requests]

    def followed_items() -> set[str]:
        return {item.item_id for following in follows(requests) for item in following.view.follow_items}

    session = await event_logs.seed(ENVIRONMENT, SESSION)
    await store.rename(session, "Streamed session")
    async with (
        scripted_runner(source, environment, gateway_service, environment_control, tmp_path),
        source.ingesting(history),
        browser_app as (app, ingress),
        asyncio.timeout(60),
    ):
        await create_browser_session(session_dispatcher, session, source, environment)
        await accepted_session(session_dispatcher, session)
        await app.login(page)
        opened = await source.opened.get()
        opened.replay.set()
        await freeze_page_clock(page)
        await page.goto(f"{ingress.url}/#/sessions/{session}")
        await expect_projected_cursor(page, source.entries[-1].cursor)
        await expect(page.get_by_text("Projected browser prefix", exact=True)).to_be_visible()
        await expect(page.get_by_text("A newer browser item", exact=True)).to_be_visible()
        # Closed disclosures show only the budgeted part of their bodies: nothing reads the rest ahead.
        await expect(
            page.locator(f'[data-session-anchor="{reasoning.cursor}"] .transcript-step-details')
        ).to_have_count(0)
        assert not body_reads(requests)
        assert not followed_items()

        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text=" and streamed suffix")))
        await expect(page.get_by_text("Projected browser prefix and streamed suffix", exact=True)).to_be_visible()
        assert not any("/ReadEntityEvidence" in url for url in urls())
        first_card = page.locator(f'[data-session-anchor="{first.cursor}"]')
        await click_evidence(first_card)
        frame_summary = first_card.locator(
            ".ui-disclosure-summary", has_text=f"Observation {observed.cursor} raw frames"
        )
        await expect(frame_summary).to_be_visible()
        # The label shares the disclosure marker's line instead of starting below it.
        summary_box = await frame_summary.bounding_box()
        label_box = await frame_summary.locator(".ui-disclosure-summary-content").bounding_box()
        assert summary_box is not None
        assert label_box is not None
        assert summary_box["y"] <= label_box["y"] <= summary_box["y"] + summary_box["height"] - label_box["height"]
        assert not any("/frames?" in url for url in urls())
        await frame_summary.click()
        # CodeBlock mounts its editor when the frame enters the viewport. Scroll the stable
        # observation row: scrolling the placeholder can race its replacement by CodeMirror.
        observation = first_card.locator(f'[data-evidence-observation="{observed.cursor}"]')
        await expect(observation.locator(".ui-code-block-placeholder, .ui-code-block")).to_be_visible()
        await observation.scroll_into_view_if_needed()
        frame = first_card.locator(".ui-code-block")
        await expect(frame).to_contain_text("test-text-delta")
        assert json_format.Parse(await frame.inner_text(), event_log_pb2.EventEntry()) == native
        await click_evidence(first_card)
        await expect(frame).to_have_count(0)
        await click_evidence(first_card)
        await expect(frame).to_contain_text("test-text-delta")
        assert json_format.Parse(await frame.inner_text(), event_log_pb2.EventEntry()) == native
        await page.screenshot(path=undeclared_outputs_dir() / "projected-evidence-reopened.png")
        await click_evidence(first_card)
        # The reasoning step and the tool call after it are one folded run, anchored at its first step.
        run = page.locator(f'[data-session-anchor="{reasoning.cursor}"]')
        await expect(page.locator(f'[data-session-anchor="{tool.cursor}"]')).to_have_count(0)
        await run.get_by_text("1 tool call, 1 reasoning step", exact=True).click()
        # A tool call is one line of its arguments; opened, it shows them as they stream in.
        tool_line = run.locator(".transcript-step-details", has_text="test-tool")
        await tool_line.locator(".ui-disclosure-summary").click()
        arguments = tool_line.locator(".ui-code-block")
        await expect(arguments.get_by_text("{", exact=True)).to_be_visible()
        source.append(
            event_pb2.Event(tool_arguments_delta=event_pb2.ToolArgumentsDelta(item_id="tool", partial_json='"path":'))
        )
        await expect(arguments.get_by_text('{"path":', exact=True)).to_be_visible()
        source.append(
            event_pb2.Event(tool_arguments_delta=event_pb2.ToolArgumentsDelta(item_id="tool", partial_json='"value"}'))
        )
        await expect(arguments.get_by_text('{"path":"value"}', exact=True)).to_be_visible()
        source.append(
            event_pb2.Event(
                item_completed=event_pb2.ItemCompleted(
                    item_id="tool", tool=event_pb2.ToolResult(output="On-demand tool output", succeeded=True)
                )
            )
        )
        await expect(tool_line.get_by_text("On-demand tool output", exact=True)).to_be_visible()
        # The output's budget keeps none of it: the open line reads it whole once the call completes.
        assert [body.field for body in body_reads(requests)] == [history_service_pb2.BODY_FIELD_TOOL_OUTPUT]
        reasoning_details = run.locator(".transcript-step-details", has_text="Reasoning")
        await expect(reasoning_details).to_be_visible()
        await reasoning_details.locator(".ui-disclosure-summary").click()
        expanded_reasoning = reasoning_details.locator(".ui-disclosure-panel .ui-markdown")
        await expect(expanded_reasoning).to_contain_text("On-demand reasoning reaches past one line.")
        await expect(expanded_reasoning.locator("strong").first).to_have_text("reaches")
        # The reasoning, past its budget and still streaming, is followed whole once opened.
        await expect(expanded_reasoning).to_have_text(
            re.compile(r"(On-demand reasoning reaches past one line\.\s*){12}")
        )
        assert followed_items() == {"reasoning"}
        await expect(page.get_by_role("navigation").get_by_text("Streamed session", exact=True)).to_be_visible()
        await review_view.capture(label="Streamed Session with tool call and reasoning open")

        await page.reload()
        await expect(page.get_by_text("Projected browser prefix and streamed suffix", exact=True)).to_have_count(1)
        assert not any(url.endswith("/ReadSessionEvents") for url in urls())
        # History's reads and follows share the ingress's HTTP/2 connection. A follow's own entry
        # appears only once its stream ends.
        assert await page.evaluate(
            """() => performance.getEntriesByType('resource').some(
                entry => entry.name.endsWith('/ListSessionTurns') && entry.nextHopProtocol === 'h2')"""
        )
        await page.screenshot(path=undeclared_outputs_dir() / "projected-session-reloaded.png")
        await expect_projected_cursor(page, source.entries[-1].cursor)
        disconnected = len(requests)
        await page.context.set_offline(True)
        await ingress.drop_connections()
        delta = source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text=" after reconnect")))
        await history_service.folded(session, delta.cursor)
        # Whether or not the delta beat the drop, nothing shown is withdrawn.
        await expect(page.get_by_text("Projected browser prefix and streamed suffix", exact=False)).to_have_count(1)
        # The old stream can deliver the delta before nginx closes it, so the rendered
        # text and cursor alone don't show that the browser has reconnected.
        async with page.expect_request(HISTORY + "FollowSession"):
            await page.context.set_offline(False)
        await expect_projected_cursor(page, delta.cursor)
        await expect(
            page.get_by_text("Projected browser prefix and streamed suffix after reconnect", exact=True)
        ).to_have_count(1)
        # Reconnecting follows on from where the stream stopped and reads nothing held again.
        reconnected = requests[disconnected:]
        assert follows(reconnected)
        assert all(0 < following.after_cursor <= delta.cursor for following in follows(reconnected))
        assert all(
            isinstance(window_read(request), history_service_pb2.FollowSessionRequest)
            for request in reconnected
            if reads_session(request, session)
        )
        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text=" again")))
        await expect(
            page.get_by_text("Projected browser prefix and streamed suffix after reconnect again", exact=True)
        ).to_have_count(1)
        await page.screenshot(path=undeclared_outputs_dir() / "projected-session-reconnected.png")


async def test_chronological_debug_is_lazy_paged_and_keeps_the_session(
    review_session_browser: SessionBrowser, review_view: VisualPage
) -> None:
    session_browser = review_session_browser
    page, source = session_browser.page, session_browser.source
    requests: list[Request] = []

    def record_request(request: Request) -> None:
        requests.append(request)

    await freeze_page_clock(page)
    await page.reload()
    page.on("request", record_request)

    def event_read_requested_after(cursor: int) -> bool:
        return any(
            query.after_cursor == cursor - 1 and query.limit == 1
            for request in requests
            if request.url.endswith("/ReadSessionEvents")
            for query in [history_service_pb2.ReadSessionEventsRequest.FromString(request.post_data_buffer or b"")]
        )

    for index in range(65):
        source.append(event_pb2.Event(native=event_pb2.Native(line=f"Unlinked packet {index}")))
    stderr = source.append(event_pb2.Event(harness_stderr=event_pb2.HarnessStderr(data=b"Debug stderr retained")))
    checkpoint = source.append(event_pb2.Event(debug_checkpoint=event_pb2.DebugCheckpoint(name="Debug checkpoint")))
    last = source.append(
        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=" and debug ready"))
    )
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix and debug ready", exact=True)).to_be_visible()
    draft = message_composer(page)
    await draft.fill("Draft survives debug inspection")
    # The button is marked until the draft syncs, and the capture shows it beside the drawer.
    await expect(page.get_by_role("button", name="Drafts", exact=True)).to_be_visible()
    assert not any(request.url.endswith("/ReadSessionObservations") for request in requests)
    await open_debug_history(page)
    dialog = page.get_by_role("dialog", name="Chronological debug")
    observations = dialog.locator("[data-debug-observation]")
    await expect(observations).to_have_count(30)
    await expect(observations.first).to_have_attribute("data-debug-observation", str(last.cursor - 29))
    await expect(observations.last).to_have_attribute("data-debug-observation", str(last.cursor))
    # The listing carries identity only, no payloads: opening the drawer must not wait on transferring
    # and parsing a page of raw entries the reader did not ask to see.
    assert await dialog.locator("pre").count() == 0
    assert not any(request.url.endswith("/ReadSessionEvents") for request in requests)
    for entry in (source.entries[-4], stderr, checkpoint, last):
        record = dialog.locator(f'[data-debug-observation="{entry.cursor}"]')
        await record.locator(".ui-disclosure-summary").click()
        frame = record.locator(".ui-code-block")
        code_or_placeholder = record.locator(".ui-code-block-placeholder, .ui-code-block")
        await expect(code_or_placeholder).to_be_visible()
        # Scrolling the placeholder can race its IntersectionObserver replacing it with
        # CodeMirror. The observation card stays mounted while its code view is lazy-mounted.
        await record.scroll_into_view_if_needed()
        await expect(frame).to_be_visible()
        assert json_format.Parse(await frame.inner_text(), event_log_pb2.EventEntry()) == entry
        assert event_read_requested_after(entry.cursor)
    # The JSON shows stderr's raw bytes as base64; the decoded text sits beside it.
    stderr_record = dialog.locator(f'[data-debug-observation="{stderr.cursor}"]')
    await expect(stderr_record.get_by_text("Debug stderr retained", exact=True)).to_be_visible()
    await review_view.capture(label="Chronological debug")
    await dialog.get_by_role("button", name="Older observations", exact=True).click()
    await expect(observations).to_have_count(30)
    await expect(observations.last).to_have_attribute("data-debug-observation", str(last.cursor - 30))
    await expect(dialog.locator("pre")).to_have_count(0)
    await dialog.get_by_role("button", name="Newer observations", exact=True).click()
    await expect(observations.last).to_have_attribute("data-debug-observation", str(last.cursor))
    await page.keyboard.press("Escape")
    await expect(dialog).to_have_count(0)
    await expect(page.locator("[data-debug-observation]")).to_have_count(0)
    await expect(draft).to_have_value("Draft survives debug inspection")

    # Follow the exact semantic observation back into the original archive, including packets
    # that have no item association. The context query ends at the selected observation.
    card = page.locator('[data-session-anchor="3"]')
    await click_evidence(card)
    await card.get_by_role("button", name="Inspect chronological context").first.click()
    await expect(observations.last).to_have_attribute("data-debug-observation", "3")
    latest = next(request for request in reversed(requests) if request.url.endswith("/ReadSessionObservations"))
    assert (
        history_service_pb2.ReadSessionObservationsRequest.FromString(latest.post_data_buffer or b"").before_cursor == 4
    )
    await dialog.get_by_role("button", name="Latest observations", exact=True).click()
    await expect(observations.last).to_have_attribute("data-debug-observation", str(last.cursor))
    await page.keyboard.press("Escape")
    await expect(dialog).to_have_count(0)
    await expect(draft).to_have_value("Draft survives debug inspection")
    await expect(card.locator(".transcript-inspection-toggle")).to_have_attribute("aria-expanded", "true")

    # Closing the drawer cancels an in-flight real archive response. A response released
    # afterwards must not repopulate the closed view or disturb the session draft.
    response_ready = asyncio.Event()
    release_response = asyncio.Event()
    response_finished = asyncio.Event()

    async def hold_debug_response(route: Route) -> None:
        response = await route.fetch()
        response_ready.set()
        await release_response.wait()
        try:
            await route.fulfill(response=response)
        finally:
            response_finished.set()

    await page.route(HISTORY + "ReadSessionObservations", hold_debug_response)
    try:
        await open_debug_history(page)
        async with asyncio.timeout(10):
            await response_ready.wait()
        async with page.expect_event(
            "requestfailed", predicate=lambda request: request.url.endswith("/ReadSessionObservations")
        ):
            await page.keyboard.press("Escape")
            release_response.set()
        async with asyncio.timeout(10):
            await response_finished.wait()
        await expect(dialog).to_have_count(0)
        await expect(page.locator("[data-debug-observation]")).to_have_count(0)
        await expect(draft).to_have_value("Draft survives debug inspection")
    finally:
        release_response.set()
        await page.unroute(HISTORY + "ReadSessionObservations", hold_debug_response)


if __name__ == "__main__":
    pytest_bazel.main()
