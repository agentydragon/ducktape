"""The built SPA consumes PostgreSQL/Electric through real HTTP/2 in Chromium.

Only the upstream runner protocol source and Kubernetes/auth boundaries are controlled. Browser
fetch and its streams, rendering, and page reload are not replaced by the visual harness's mocks.
"""

import asyncio
import json
import re
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from dataclasses import replace
from functools import partial
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlsplit
from uuid import UUID, uuid4

import grpc
import pytest
import pytest_bazel
from google.protobuf import json_format
from kubernetes_asyncio import client as k8s_client
from playwright.async_api import (
    APIResponse,
    Locator,
    Page,
    Request,
    Response,
    Route,
    TimeoutError as PlaywrightTimeoutError,
    expect,
)
from python.runfiles import Runfiles
from sqlalchemy import func, select, update

from agentplane.app import app_service_pb2
from agentplane.app.frontend.testing.history_interactions import (
    frames,
    holding_still,
    read_at,
    scroll_into_tool_output,
    tool_call_in,
    wheel,
)
from agentplane.app.testing import thread_view_marks
from agentplane.app.testing.connect import procedure, rpc
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.history_requests import older_page_bound
from agentplane.app.testing.http2_proxy import Ingress
from agentplane.app.testing.replication_source import SANDBOX, SESSION, ReplicationSource
from agentplane.app.testing.thread_browser import (
    BrowserApp,
    ThreadBrowser,
    append_items,
    capture_reading_anchor,
    create_browser_session,
    expect_projected_cursor,
    expect_reading_anchor,
    message_composer,
    scripted_runner,
)
from agentplane.app.testing.thread_test_support import ThreadHTTP
from agentplane.controlplane.environments.testing.sandboxcluster.kubernetes import SandboxCluster
from agentplane.controlplane.session_dispatcher.client import SandboxControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.history_service.api.history import history_service_pb2
from agentplane.history_service.channels import Channel
from agentplane.history_service.fold.models import (
    ThreadCheckpoint,
    ThreadEntity,
    ThreadEvidence,
    ThreadHistorySummary,
    ThreadNativeLink,
    ThreadPayloadChunk,
    ThreadPayloadManifest,
)
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.history_service.testing.protojson import thread_entity_from_record, thread_entity_state_bytes
from agentplane.proto import command_pb2, event_log_pb2, event_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import DESKTOP, MOBILE, SMALL_MOBILE, Viewport


async def route_once(page: Page, url: str, handler: Callable[[Route], Awaitable[None]]) -> None:
    """Hand `handler` the first request matching `url`; later ones fall through to the network.

    Unlike `page.route(..., times=1)`, the route stays registered, so request interception stays on
    until the test unroutes. Dropping the last route disables interception in Chromium, and a request
    the page issues at that moment can stay paused forever.
    """
    handled = False

    async def first(route: Route) -> None:
        nonlocal handled
        if handled:
            await route.fallback()
            return
        handled = True
        await handler(route)

    await page.route(url, first)


async def wait_for_async_function(page: Page, expression: str, arg: object = None) -> Any:
    """Call the async page function `expression` with `arg` each frame until it resolves truthy; return that value.

    `Page.wait_for_function` cannot wait on an async function: it takes the first call's Promise, which is
    truthy, for success, whatever the Promise then settles to.
    """
    # Page.wait_for_function's default timeout.
    async with asyncio.timeout(30):
        return await page.evaluate(
            f"""async arg => {{
                const predicate = {expression};
                for (;;) {{
                    const value = await predicate(arg);
                    if (value) return value;
                    await new Promise(requestAnimationFrame);
                }}
            }}""",
            arg,
        )


DISPATCHER = "**/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcher/"
HISTORY = "**/upstream/history/agentplane.history_service.HistoryService/"


def dispatched_command_id(body: bytes) -> str:
    return session_dispatcher_pb2.SubmitInputResponse.FromString(body).dispatch.command_id


def reads_thread(request: Request, thread: UUID) -> bool:
    return request.url.endswith("/ReadThreadEntities") and history_service_pb2.ReadThreadEntitiesRequest.FromString(
        request.post_data_buffer or b""
    ).session_id == str(thread)


@pytest.fixture
async def review_thread_browser(
    review_view: VisualPage, thread_browser_session: Callable[[Page], AbstractAsyncContextManager[ThreadBrowser]]
) -> AsyncIterator[ThreadBrowser]:
    # The wrapper exists before the shared session logs in or navigates.
    async with thread_browser_session(review_view.page) as browser:
        yield browser


async def test_retained_volume_lifecycle_over_binary_connect(
    browser_app: BrowserApp, page: Page, sandbox: SandboxCluster
) -> None:
    prefix = "**/upstream/environments/agentplane.environments.v1.EnvironmentService/"

    def check_binary(response: Response) -> None:
        assert response.ok, response.status
        assert response.request.method == "POST"
        assert response.request.headers["content-type"] == "application/proto"
        assert response.headers["content-type"] == "application/proto"

    async with browser_app as (app, ingress):
        await app.login(page)
        async with page.expect_response(prefix + "ListVolumes") as listing:
            await page.goto(f"{ingress.url}/#/sandboxes")
        check_binary(await listing.value)
        await page.get_by_text("Create a retained volume", exact=True).click()
        await page.get_by_label("Storage class", exact=True).fill("test-storage")
        async with page.expect_response(prefix + "CreateVolume") as creating:
            await page.get_by_role("button", name="Create volume", exact=True).click()
        check_binary(await creating.value)

        await page.goto(f"{ingress.url}/#/volumes")
        row = page.get_by_role("row").filter(has_text="test-storage")
        await row.get_by_role("button", name="Delete volume").click()
        async with page.expect_response(prefix + "DeleteVolume") as deleting:
            await page.get_by_role("dialog").get_by_role("button", name="Delete volume", exact=True).click()
        # The test API server adds PVC protection but runs no controller to release an unused claim.
        result = await deleting.value
        assert result.status == 503
        assert (await result.json())["code"] == "unavailable"
        retry = row.get_by_role("button", name="Retry deleting volume")
        await expect(retry).to_be_visible()
        core = k8s_client.CoreV1Api(sandbox.server.api)
        claims = await core.list_namespaced_persistent_volume_claim(sandbox.namespace)
        (claim,) = [item for item in claims.items if item.spec.storage_class_name == "test-storage"]
        assert claim.metadata.deletion_timestamp is not None
        assert claim.spec.storage_class_name == "test-storage"
        claim.metadata.finalizers.remove("kubernetes.io/pvc-protection")
        await core.replace_namespaced_persistent_volume_claim(claim.metadata.name, sandbox.namespace, claim)

        await retry.click()
        async with page.expect_response(prefix + "DeleteVolume") as retrying:
            await page.get_by_role("dialog").get_by_role("button", name="Delete volume", exact=True).click()
        check_binary(await retrying.value)
        await expect(page.get_by_text("No retained volumes.", exact=True)).to_be_visible()


async def test_archived_thread_page_survives_deleted_sandbox_and_reload(
    review_view: VisualPage,
    browser_app: BrowserApp,
    store: ThreadHTTP,
    event_logs: SessionHistory,
    history: History,
    thread_source: ReplicationSource,
    sandbox: SandboxCluster,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    page = review_view.page
    thread_id = await event_logs.seed(SANDBOX, SESSION)
    await create_browser_session(session_dispatcher, thread_id, thread_source, sandbox)
    await history.set_attached(thread_id, thread_source.attached)
    await history.record(thread_id, thread_source.entries)
    await sandbox.remove_sandbox()
    await store.rename(thread_id, "Test archived thread")
    async with browser_app as (app, ingress):
        await app.login(page)
        url = f"{ingress.url}/#/threads/{thread_id}"
        await page.goto(url)
        await expect_projected_cursor(page, thread_source.entries[-1].cursor)
        await expect(page.get_by_role("textbox", name="Thread name", exact=True)).to_have_value("Test archived thread")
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
        await expect_projected_cursor(page, thread_source.entries[-1].cursor)
        await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
        await expect(
            page.get_by_text(
                "Session detached. The previous Environment was deleted. You can still read the conversation.",
                exact=True,
            )
        ).to_be_visible()
        await expect(page.get_by_role("navigation").get_by_text("Test archived thread", exact=True)).to_be_visible()
        await review_view.capture(label="Archived Thread after reload")
        assert await event_logs.events(thread_id, limit=100) == thread_source.entries


async def _seed_navigation_threads(
    event_logs: SessionHistory,
    history: History,
    store: ThreadHTTP,
    session_dispatcher: SessionDispatcherClient,
    sandbox: SandboxCluster,
    *,
    count: int,
) -> tuple[list[UUID], list[ReplicationSource]]:
    """Threads of 130 messages, "Thread N message M", named "Test navigation thread N".

    Every message's row is numbered above the rows of the thread's opening and view state, so the newest 120 rows
    are messages 129 down to 10.
    """
    threads: list[UUID] = []
    sources: list[ReplicationSource] = []
    for number in range(count):
        source = ReplicationSource(sandbox_uid=sandbox.uid)
        source.attached.session_id = f"test-navigation-session-{number}"
        source.append(event_pb2.Event(harness_started=event_pb2.HarnessStarted(pid=123)))
        source.append(event_pb2.Event(turn_started=event_pb2.TurnStarted(turn_id="test-navigation-turn")))
        for index in range(130):
            item_id = f"test-navigation-item-{index}"
            source.append(
                event_pb2.Event(
                    item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
                )
            )
            source.append(
                event_pb2.Event(
                    item_completed=event_pb2.ItemCompleted(item_id=item_id, text=f"Thread {number} message {index}")
                )
            )
        thread = await event_logs.seed(SANDBOX, source.attached.session_id)
        await create_browser_session(session_dispatcher, thread, source, sandbox)
        await history.set_attached(thread, source.attached)
        # The fold numbers the view state's row after the rows of the first page it folds, which holds whatever the
        # ingress had committed of a push by then. Folding the opening alone first keeps the row below every message.
        await history.record(thread, source.entries[:2])
        await history.record(thread, source.entries[2:])
        await store.rename(thread, f"Test navigation thread {number}")
        threads.append(thread)
        sources.append(source)
    return threads, sources


type Navigation = tuple[list[UUID], list[ReplicationSource], Ingress]


@pytest.fixture
async def navigation(
    page: Page,
    browser_app: BrowserApp,
    store: ThreadHTTP,
    event_logs: SessionHistory,
    history: History,
    sandbox: SandboxCluster,
    session_dispatcher: SessionDispatcherClient,
) -> AsyncIterator[Navigation]:
    """The seeded navigation threads and their sources, with `page` logged in to the app's ingress."""
    threads, sources = await _seed_navigation_threads(event_logs, history, store, session_dispatcher, sandbox, count=2)
    async with browser_app as (app, ingress):
        await app.login(page)
        yield threads, sources, ingress


async def test_switching_threads_starts_at_each_threads_tail(page: Page, navigation: Navigation) -> None:
    threads, _, ingress = navigation
    await page.goto(f"{ingress.url}/#/threads/{threads[0]}")
    await page.get_by_text("Thread 0 message 129", exact=True).wait_for(state="visible")
    await page.get_by_role("region", name="Thread history", exact=True).hover()
    # The eager initial load holds message 40 (well up from the tail) but not the thread's start;
    # scrolling all the way up lands at the top of what's already loaded -- mounting message 40 --
    # and, being within a screen of that top, triggers the fetch for the page before it.
    async with page.expect_request(lambda request: older_page_bound(request) is not None):
        await page.mouse.wheel(0, -10_000)
    await expect(page.get_by_text("Thread 0 message 40", exact=True)).to_be_visible()
    for number in (1, 0):
        async with page.expect_request(partial(reads_thread, thread=threads[number])):
            await page.locator(".agentplane-thread-list-row-name", has_text=f"Test navigation thread {number}").click()
        await expect(page.get_by_role("textbox", name="Thread name", exact=True)).to_have_value(
            f"Test navigation thread {number}"
        )
        await page.get_by_text(f"Thread {number} message 129", exact=True).wait_for(state="visible")
    await page.screenshot(path=undeclared_outputs_dir() / "thread-navigation.png")


async def test_returning_to_a_thread_lays_its_rows_out_at_the_heights_they_had(
    page: Page, navigation: Navigation
) -> None:
    """The history lays an unmeasured row out at a flat guess; one it has read before, at the height
    it read. Rows read on a thread's first visit are laid out at those heights on the return."""
    threads, _, ingress = navigation
    await page.goto(f"{ingress.url}/#/threads/{threads[0]}")
    await expect(page.get_by_text("Thread 0 message 129", exact=True)).to_be_visible(timeout=30_000)
    for number in (1, 0):
        await page.locator(".agentplane-thread-list-row-name", has_text=f"Test navigation thread {number}").click()
        await expect(page.get_by_text(f"Thread {number} message 129", exact=True)).to_be_visible(timeout=30_000)
    remembered = [entry.error for entry in await thread_view_marks.estimate_errors(page) if entry.remembered]
    assert remembered, "no row on the return was laid out from what the first visit read"
    assert max(abs(error) for error in remembered) <= 2, remembered


def _entity_handles(requests: list[Request]) -> set[str]:
    return {
        handle
        for request in requests
        if "/sync/entities?" in request.url
        for handle in parse_qs(urlsplit(request.url).query).get("handle", [])
    }


def _body_owners_read(requests: list[Request]) -> list[str]:
    """Read the owner bindings from chunk subsets, preserving duplicate reads."""
    owners: list[str] = []
    for request in requests:
        if request.method == "POST" and "/sync/chunks/" in request.url:
            subset = json.loads(request.post_data or "{}")
            bindings = re.findall(r"owner_id\s*=\s*\$(\d+)", subset["where"])
            assert bindings, subset
            owners.extend(subset["params"][key] for key in bindings)
    return owners


async def install_cache_probe(page: Page) -> None:
    await page.add_init_script(
        path=Runfiles.CreateOrRaise().root() / "ducktape/agentplane/app/frontend/testing/bundled/cache_probe.js"
    )


async def _reload_from_checkpoint(page: Page, thread: str, ingress: Ingress) -> None:
    position = await wait_for_async_function(page, "thread => window.cacheProbe.checkpoint(thread)", thread)
    # Filtered subset POSTs can reach the same endpoint before the log resumes.
    async with page.expect_request(
        lambda request: request.method == "GET" and f"/threads/{thread}/sync/entities?" in request.url
    ) as log:
        await page.goto(f"{ingress.url}/#/threads/{thread}", wait_until="domcontentloaded")
    request = await log.value
    query = parse_qs(urlsplit(request.url).query)
    assert query["handle"] == [position["handle"]]
    assert query["offset"] == [position["offset"]]


type CachedThread = tuple[str, Ingress]


@pytest.fixture
async def cached_thread(
    page: Page,
    browser_app: BrowserApp,
    store: ThreadHTTP,
    event_logs: SessionHistory,
    history: History,
    sandbox: SandboxCluster,
    session_dispatcher: SessionDispatcherClient,
) -> AsyncIterator[CachedThread]:
    """Open one thread and wait for its first saved window."""
    (thread_id,), _ = await _seed_navigation_threads(event_logs, history, store, session_dispatcher, sandbox, count=1)
    thread = str(thread_id)
    async with browser_app as (app, ingress):
        await app.login(page)
        await install_cache_probe(page)
        await page.goto(f"{ingress.url}/#/threads/{thread}")
        # The first visit bootstraps the Electric shape before the tail can render.
        await page.get_by_text("Thread 0 message 129", exact=True).wait_for(state="visible")
        await wait_for_async_function(page, "thread => window.cacheProbe.populated(thread)", thread)
        yield thread, ingress


async def test_reload_repairs_incomplete_saved_window(page: Page, cached_thread: CachedThread) -> None:
    thread, ingress = cached_thread
    tail = page.get_by_text("Thread 0 message 129", exact=True)
    # Stop the app before editing its database so a late checkpoint cannot overwrite the edit.
    await page.goto(f"{ingress.url}/auth/me")
    await page.evaluate("thread => window.cacheProbe.dropInteriorItem(thread)", thread)
    full_syncs: list[Request] = []

    def record(request: Request) -> None:
        if (
            request.method == "POST"
            and "/sync/entities?" in request.url
            and "where" not in json.loads(request.post_data or "{}")
        ):
            full_syncs.append(request)

    page.on("request", record)
    await page.goto(f"{ingress.url}/#/threads/{thread}", wait_until="domcontentloaded")
    await tail.wait_for(state="visible")
    assert full_syncs

    # The fresh checkpoint must replace the old entry despite the compare-and-swap guard.
    await wait_for_async_function(page, "thread => window.cacheProbe.populated(thread)", thread)
    await page.goto(f"{ingress.url}/auth/me")
    full_syncs.clear()
    await _reload_from_checkpoint(page, thread, ingress)
    await tail.wait_for(state="visible")
    assert not full_syncs


@pytest.mark.usefixtures("cached_thread")
async def test_storage_settings_show_cached_thread_usage(review_view: VisualPage) -> None:
    page = review_view.page
    await page.get_by_role("button", name="Settings", exact=True).click()
    await page.get_by_role("tab", name="Storage", exact=True).click()
    storage = page.get_by_role("tabpanel", name="Storage", exact=True)
    usage = storage.get_by_text("1 thread window · 90 message bodies", exact=True)
    await expect(usage).to_be_visible()
    await expect(storage.get_by_text("used (estimated)")).to_be_visible()

    # Chromium's origin-wide estimate fluctuates with unrelated writes. Give only the
    # visual refresh a fixed estimate and keep reading the actual Thread cache.
    await page.evaluate("navigator.storage.estimate = async () => ({usage: 1.5 * 2 ** 20, quota: 4 * 2 ** 30})")
    try:
        await storage.get_by_role("button", name="Refresh").click()
        await expect(storage.get_by_text("1.5 MiB of 4 GiB used (estimated)", exact=True)).to_be_visible()
    finally:
        await page.evaluate("delete navigator.storage.estimate")
    await expect(usage).to_be_visible()
    await review_view.capture(name="settings-thread-cache", target=page.get_by_role("dialog"))


async def test_disk_cache_resumes_rows_and_reads_only_the_missing_body(page: Page, cached_thread: CachedThread) -> None:
    thread, ingress = cached_thread
    await page.goto(f"{ingress.url}/auth/me")
    tail = page.get_by_text("Thread 0 message 129", exact=True)
    # Drop one complete revision while leaving its row in the saved window.
    await page.evaluate(
        "args => window.cacheProbe.dropBody(args)", {"thread": thread, "item": "test-navigation-item-128"}
    )
    requests: list[Request] = []

    def record(request: Request) -> None:
        requests.append(request)

    page.on("request", record)
    release = asyncio.Event()

    async def hold_log(route: Route) -> None:
        await release.wait()
        await route.continue_()

    await route_once(page, f"**/threads/{thread}/sync/entities?*", hold_log)
    try:
        await _reload_from_checkpoint(page, thread, ingress)
        await expect(tail).to_be_visible()
        await expect(page.get_by_text("Thread 0 message 128", exact=True)).to_be_visible()
        assert not any(request.method == "POST" and "/sync/entities?" in request.url for request in requests)
        assert _body_owners_read(requests) == ["test-navigation-item-128"]
    finally:
        release.set()


async def test_cross_tab_logout_clears_history_but_preserves_drafts(page: Page, cached_thread: CachedThread) -> None:
    _, ingress = cached_thread
    await page.reload(wait_until="domcontentloaded")
    await expect(page.get_by_text("Thread 0 message 129", exact=True)).to_be_visible()
    # Sign out from another tab while the restored window still has an open database.
    logout = await page.context.new_page()
    await logout.goto(f"{ingress.url}/auth/me")
    await logout.evaluate("""async () => {
      localStorage.setItem("test-pending-input", "draft");
      await fetch("/auth/logout", {method: "POST", redirect: "manual"});
    }""")
    await wait_for_async_function(
        logout, "async () => !(await navigator.storageBuckets.keys()).includes('agentplane-history')"
    )
    assert await logout.evaluate("localStorage.getItem('test-pending-input')") == "draft"
    await logout.close()


async def test_returning_to_a_thread_reads_only_what_changed_while_the_reader_was_away(
    page: Page, navigation: Navigation, history: History
) -> None:
    threads, sources, ingress = navigation
    requests: list[Request] = []
    chunks_read = asyncio.Event()

    def of(thread: UUID, since: int = 0) -> list[Request]:
        return [request for request in requests[since:] if f"/threads/{thread}/sync/" in request.url]

    # Playwright cannot register a builtin method such as `list.append` as a handler.
    def record(request: Request) -> None:
        requests.append(request)
        if "/sync/chunks/" in request.url:
            chunks_read.set()

    page.on("request", record)

    async def open_thread(number: int) -> None:
        async with page.expect_request(partial(reads_thread, thread=threads[number])):
            await page.locator(".agentplane-thread-list-row-name", has_text=f"Test navigation thread {number}").click()

    region = page.get_by_role("region", name="Thread history", exact=True)
    # A short viewport mounts few of the window's rows, whose bodies a reader's view reads on mounting.
    await page.set_viewport_size({**DESKTOP.size, "height": 300})
    await page.goto(f"{ingress.url}/#/threads/{threads[0]}")
    await expect_projected_cursor(page, sources[0].entries[-1].cursor)
    await expect(page.get_by_text("Thread 0 message 129", exact=True)).to_be_visible()

    async def expect_preloaded(indices: range) -> None:
        expected = {f"test-navigation-item-{index}" for index in indices}
        async with asyncio.timeout(30):
            while True:
                chunks_read.clear()
                actual = set(_body_owners_read(of(threads[0])))
                if len(actual) >= len(expected):
                    assert actual == expected
                    return
                await chunks_read.wait()

    # Include bodies outside the short viewport.
    await expect_preloaded(range(40, 130))
    await page.set_viewport_size(DESKTOP.size)
    await region.hover()
    async with page.expect_request(lambda request: older_page_bound(request) is not None):
        await page.mouse.wheel(0, -10_000)
    await expect(page.get_by_text("Thread 0 message 40", exact=True)).to_be_visible()
    await expect_preloaded(range(10, 130))
    first_visit = of(threads[0])
    held_down_to = min(bound for request in first_visit if (bound := older_page_bound(request)) is not None)
    (handle,) = _entity_handles(first_visit)

    await open_thread(1)
    await expect(page.get_by_text("Thread 1 message 129", exact=True)).to_be_visible()
    # A message lands in the thread while the reader is elsewhere.
    source = sources[0]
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
                item_id="test-navigation-item-away", text="Thread 0 message while away"
            )
        )
    )
    await history.record(threads[0], source.entries[-2:])

    mark = len(requests)
    resume_scope = asyncio.Event()

    async def hold_scope(route: Route) -> None:
        await resume_scope.wait()
        await route.continue_()

    await route_once(page, HISTORY + "ReadThreadEntities", hold_scope)
    await open_thread(0)
    catchup = page.get_by_text("Showing saved messages. Checking for updates…", exact=True)
    try:
        await expect(catchup).to_be_visible()
        await expect(page.get_by_text("Thread 0 message 129", exact=True)).to_be_visible()
        await page.screenshot(path=undeclared_outputs_dir() / "thread-return-catching-up.png")
    finally:
        resume_scope.set()
    await expect(catchup).to_have_count(0)
    await expect(page.get_by_text("Thread 0 message while away", exact=True)).to_be_visible(timeout=30_000)
    await page.screenshot(path=undeclared_outputs_dir() / "thread-returned-to.png")
    returned = of(threads[0], mark)
    # No row is read again: the thread's log is followed on from where the reader left it.
    assert not [request for request in returned if request.method == "POST" and "/sync/entities?" in request.url]
    (read, *_) = [request for request in returned if "/sync/entities?" in request.url]
    query = parse_qs(urlsplit(read.url).query)
    assert (query["handle"], query["offset"][0] not in {"now", "-1"}) == ([handle], True)
    # Nor is a body already held: the one read is the message that arrived.
    assert _body_owners_read(returned) in ([], ["test-navigation-item-away"])

    # The pages loaded before the reader left are still held: the next one is the page before them.
    await region.hover()
    async with page.expect_request(lambda request: older_page_bound(request) is not None) as older:
        await page.mouse.wheel(0, -10_000)
    next_page = older_page_bound(await older.value)
    assert next_page is not None
    assert next_page < held_down_to


async def test_projection_epoch_replacement_retires_old_requests_and_preserves_draft(
    thread_browser: ThreadBrowser,
) -> None:
    page = thread_browser.page
    thread = await thread_browser.event_logs.seed(SANDBOX, SESSION)
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    draft = message_composer(page)
    await draft.fill("Draft survives projection replacement")
    previous = await page.request.post(
        f"{thread_browser.ingress.url}{procedure('history', 'ReadThreadEntities')}",
        data=history_service_pb2.ReadThreadEntitiesRequest(
            session_id=str(thread), range=history_service_pb2.EntityRange(limit=1)
        ).SerializeToString(),
        headers={
            "Origin": thread_browser.ingress.url,
            "Content-Type": "application/proto",
            "Connect-Protocol-Version": "1",
        },
    )
    assert previous.ok
    old_scope = history_service_pb2.ReadThreadEntitiesResponse.FromString(await previous.body())
    assert old_scope.projection_epoch
    ready = asyncio.Event()
    release = asyncio.Event()
    finished = asyncio.Event()

    def rebuilt_reference(
        reference: history_service_pb2.ThreadPayloadReference,
    ) -> history_service_pb2.ThreadPayloadReference:
        rebuilt = history_service_pb2.ThreadPayloadReference()
        rebuilt.CopyFrom(reference)
        rebuilt.projection_epoch = "test-rebuilt-epoch"
        return rebuilt

    async def hold_old_evidence(route: Route) -> None:
        response = await route.fetch()
        assert response.ok
        ready.set()
        await release.wait()
        try:
            await route.fulfill(response=response)
        finally:
            finished.set()

    await page.route(HISTORY + "ReadEntityEvidence", hold_old_evidence)
    try:
        await click_evidence(page.locator('[data-thread-anchor="3"]'))
        async with asyncio.timeout(15):
            await ready.wait()

        # Stand in for an explicit background rebuild's atomic epoch publication.
        # This touches only the disposable test database; the live app and Electric
        # must detect replacement without a page reload or a custom client reset.
        async with thread_browser.history.sessions() as session, session.begin():
            rows = list(await session.scalars(select(ThreadEntity).where(ThreadEntity.thread_id == thread)))
            for row in rows:
                entity = thread_entity_from_record(row)
                row.projection_epoch = "test-rebuilt-epoch"
                variant = entity.WhichOneof("entity")
                if variant == "item":
                    item = entity.item
                    for field in ("text_ref", "arguments_ref", "output_ref"):
                        if item.HasField(field):
                            getattr(item, field).CopyFrom(rebuilt_reference(getattr(item, field)))
                elif variant == "confirmed_input" and entity.confirmed_input.HasField("input_ref"):
                    entity.confirmed_input.input_ref.CopyFrom(rebuilt_reference(entity.confirmed_input.input_ref))
                elif variant == "command" and entity.command.HasField("input_ref"):
                    entity.command.input_ref.CopyFrom(rebuilt_reference(entity.command.input_ref))
                row.state = thread_entity_state_bytes(entity)
            for model in (
                ThreadCheckpoint,
                ThreadPayloadManifest,
                ThreadPayloadChunk,
                ThreadEvidence,
                ThreadNativeLink,
            ):
                await session.execute(
                    update(model).where(model.thread_id == thread).values(projection_epoch="test-rebuilt-epoch")
                )
            await session.execute(
                update(ThreadPayloadChunk)
                .where(ThreadPayloadChunk.thread_id == thread, ThreadPayloadChunk.owner_id == "test-browser-item")
                .values(text="Test replaced prefix")
            )

        await expect(page.get_by_text("Test replaced prefix", exact=True)).to_be_visible(timeout=20_000)
        await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(0)
        await expect(draft).to_have_value("Draft survives projection replacement")
        await expect(
            page.locator('[data-thread-anchor="3"] .ui-disclosure-summary[aria-expanded="true"]')
        ).to_have_count(0)
        release.set()
        async with asyncio.timeout(15):
            await finished.wait()
        await expect(
            page.locator('[data-thread-anchor="3"] .ui-disclosure-summary[aria-expanded="true"]')
        ).to_have_count(0)
        await expect(page.get_by_text("Test replaced prefix", exact=True)).to_be_visible()

        stale = await page.request.get(
            f"{thread_browser.ingress.url}/threads/{thread}/sync/entities",
            params={"projection_epoch": old_scope.projection_epoch, "offset": "now"},
        )
        assert stale.status == 410
        await page.screenshot(path=undeclared_outputs_dir() / "projected-epoch-replacement.png")
    finally:
        release.set()
        if ready.is_set():
            async with asyncio.timeout(15):
                await finished.wait()
        await page.unroute(HISTORY + "ReadEntityEvidence", hold_old_evidence)


async def test_projected_browser_streams_runner_events_and_loads_evidence_lazily(
    review_view: VisualPage,
    browser_app: BrowserApp,
    store: ThreadHTTP,
    event_logs: SessionHistory,
    history: History,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    gateway_service: DispatcherProcess,
    sandbox_control: SandboxControlClient,
    session_dispatcher: SessionDispatcherClient,
    tmp_path: Path,
) -> None:
    page = review_view.page
    source = ReplicationSource(sandbox_uid=sandbox.uid)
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
    requests: list[str] = []
    body_reads: list[Request] = []
    closed_disclosures_read = asyncio.Event()

    def observe(request: Request) -> None:
        requests.append(request.url)
        if request.method == "POST" and "/sync/chunks/" in request.url:
            body_reads.append(request)
            if {"reasoning", "tool"}.issubset(_body_owners_read(body_reads)):
                closed_disclosures_read.set()

    successful_body_reads: list[Request] = []

    def record_body_response(response: Response) -> None:
        if response.ok and response.request.method == "POST" and "/sync/chunks/" in response.url:
            successful_body_reads.append(response.request)

    page.on("response", record_body_response)
    page.on("request", observe)
    thread = await event_logs.seed(SANDBOX, SESSION)
    await store.rename(thread, "Streamed thread")
    async with (
        scripted_runner(source, sandbox, gateway_service, sandbox_control, tmp_path),
        source.ingesting(history),
        browser_app as (app, ingress),
        asyncio.timeout(60),
    ):
        await create_browser_session(session_dispatcher, thread, source, sandbox)
        await accepted_session(session_dispatcher, thread)
        await app.login(page)
        opened = await source.opened.get()
        opened.replay.set()
        await page.goto(f"{ingress.url}/#/threads/{thread}")
        await expect_projected_cursor(page, source.entries[-1].cursor)
        await expect(page.get_by_text("Projected browser prefix", exact=True)).to_be_visible()
        await expect(page.get_by_text("A newer browser item", exact=True)).to_be_visible()
        # The window reads the bodies of closed disclosures ahead of any opening, and shows none.
        await closed_disclosures_read.wait()
        await expect(page.locator(f'[data-thread-anchor="{reasoning.cursor}"] .transcript-step-details')).to_have_count(
            0
        )
        await expect(page.get_by_text("On-demand tool output", exact=True)).to_have_count(0)

        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text=" and streamed suffix")))
        await expect(page.get_by_text("Projected browser prefix and streamed suffix", exact=True)).to_be_visible()
        assert not any("/ReadEntityEvidence" in url for url in requests)
        first_card = page.locator(f'[data-thread-anchor="{first.cursor}"]')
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
        assert not any("/frames?" in url for url in requests)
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
        run = page.locator(f'[data-thread-anchor="{reasoning.cursor}"]')
        await expect(page.locator(f'[data-thread-anchor="{tool.cursor}"]')).to_have_count(0)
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
        reasoning_details = run.locator(".transcript-step-details", has_text="Reasoning")
        await expect(reasoning_details).to_be_visible()
        await reasoning_details.locator(".ui-disclosure-summary").click()
        expanded_reasoning = reasoning_details.locator(".ui-disclosure-panel .ui-markdown")
        await expect(expanded_reasoning).to_contain_text("On-demand reasoning reaches past one line.")
        await expect(expanded_reasoning.locator("strong").first).to_have_text("reaches")
        await expect(page.get_by_role("navigation").get_by_text("Streamed thread", exact=True)).to_be_visible()
        await review_view.capture(label="Streamed Thread with tool call and reasoning open")

        await page.reload()
        await expect(page.get_by_text("Projected browser prefix and streamed suffix", exact=True)).to_have_count(1)
        assert not any(url.endswith("/ReadSessionEvents") for url in requests)
        assert await page.evaluate(
            """() => performance.getEntriesByType('resource').some(
                entry => entry.name.includes('/sync/entities?') && entry.nextHopProtocol === 'h2')"""
        )
        await page.screenshot(path=undeclared_outputs_dir() / "projected-thread-reloaded.png")
        reads_before_disconnect = len(successful_body_reads)
        await page.context.set_offline(True)
        await ingress.drop_connections()
        delta = source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text=" after reconnect")))
        await history_service.folded(thread, delta.cursor)
        # Whether or not the delta beat the drop, nothing shown is withdrawn.
        await expect(page.get_by_text("Projected browser prefix and streamed suffix", exact=False)).to_have_count(1)
        await page.context.set_offline(False)
        # History folded the delta while offline. Wait for Electric to catch up in the browser
        # before starting the assertion timeout for the rendered payload.
        await expect_projected_cursor(page, delta.cursor)
        await expect(
            page.get_by_text("Projected browser prefix and streamed suffix after reconnect", exact=True)
        ).to_have_count(1)
        # A restored complete revision needs no payload stream until it grows. Reconnecting
        # may fetch the new revision of "first", but no other saved bodies.
        reconnect_reads = successful_body_reads[reads_before_disconnect:]
        assert len(reconnect_reads) <= 1
        if reconnect_reads:
            body = reconnect_reads[0].post_data_json
            assert isinstance(body, dict)
            owner, generation = body["params"].values()
            assert owner == "first"
            assert int(generation) > 0
        # Once following this payload, subsequent deltas arrive without further subset requests.
        following = len(body_reads)
        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text=" again")))
        await expect(
            page.get_by_text("Projected browser prefix and streamed suffix after reconnect again", exact=True)
        ).to_have_count(1)
        assert len(body_reads) == following
        await page.screenshot(path=undeclared_outputs_dir() / "projected-thread-reconnected.png")


@pytest.mark.parametrize(
    ("viewport", "viewport_name"), [(DESKTOP, "desktop"), (MOBILE, "phone")], ids=["desktop", "phone"]
)
async def test_chronological_debug_is_lazy_paged_and_keeps_the_thread(
    review_thread_browser: ThreadBrowser, review_view: VisualPage, viewport_name: str
) -> None:
    thread_browser = review_thread_browser
    page, source = thread_browser.page, thread_browser.source
    requests: list[Request] = []

    def record_request(request: Request) -> None:
        requests.append(request)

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
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix and debug ready", exact=True)).to_be_visible()
    draft = message_composer(page)
    await draft.fill("Draft survives debug inspection")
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
    await review_view.capture(label=f"Chronological debug on {viewport_name}")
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
    card = page.locator('[data-thread-anchor="3"]')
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
    # afterwards must not repopulate the closed view or disturb the thread draft.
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


async def test_browser_replays_streams_and_reloads_one_exact_thread(thread_browser: ThreadBrowser) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=" and live suffix")))
    complete_text = "Test retained prefix and live suffix"
    await expect(page.get_by_text(complete_text, exact=True)).to_be_visible()
    body_reads: list[Request] = []

    def observe(request: Request) -> None:
        if request.method == "POST" and "/sync/chunks/" in request.url:
            body_reads.append(request)

    page.on("request", observe)
    source.append(
        event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id="test-browser-item", text=complete_text))
    )
    # The later item's row follows the completion's on the same log, so its body is read after any
    # read the completion caused.
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-browser-later", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-later", text="Test later item")))
    await expect(page.get_by_text("Test later item", exact=True)).to_be_visible()
    owners = _body_owners_read(body_reads)
    assert "test-browser-later" in owners
    # Completing with the streamed text must not fetch the same body again.
    assert "test-browser-item" not in owners
    source.attached.active_turn_id = ""
    source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_COMPLETED)
        )
    )
    await expect(page.get_by_role("img", name="Streaming", exact=True)).to_have_count(0)
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()

    # Reload replaces the JS document, including component memory and its Electric collections. Durable
    # synchronization must rebuild the same text once, not append the prefix to the live card a second time.
    await page.reload()
    await expect(page.get_by_text(complete_text, exact=True)).to_have_count(1)
    await expect(page.get_by_role("img", name="Streaming", exact=True)).to_have_count(0)
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    assert await thread_browser.event_logs.events(thread.id, limit=100) == source.entries


async def test_composer_drafts_fork_across_tabs_and_restore_offline(thread_browser: ThreadBrowser) -> None:
    page = thread_browser.page
    await thread_browser.start_replay()
    composer = message_composer(page)
    drafts = page.get_by_role("button", name=re.compile(r"^Drafts"))
    path = "**/upstream/app/agentplane.app.AppService/{ListThreadDrafts,WriteThreadDraft}"

    def saved(response: Response) -> bool:
        return response.request.method == "POST" and response.url.endswith("/WriteThreadDraft") and response.ok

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
    # An online return to this Thread can restore this tab's selected revision even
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
    try:
        await second.goto(page.url)
        second_composer = message_composer(second)
        second_drafts = second.get_by_role("button", name=re.compile(r"^Drafts"))
        await expect(second_drafts).to_have_accessible_name("Drafts (1)")
        await second_drafts.click()
        await second.get_by_role("menuitem", name=re.compile("Original draft")).click()
        await expect(second_composer).to_have_value("Original draft from the first tab")
        await expect(second_drafts).to_have_accessible_name("Drafts")

        async with page.expect_response(saved):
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
        body = app_service_pb2.WriteThreadDraftRequest.FromString((await synced.value).request.post_data_buffer or b"")
        assert body.HasField("sequence")
        assert body.text == "Independent edit in the second tab"
        await expect(second.get_by_text("Saved as a separate draft", exact=True)).to_be_visible()
        await expect(second_drafts).to_have_accessible_name("Drafts (1)")
        await expect(composer).to_have_value("Online edit in the first tab")

        # A fresh online document verifies the account before restoring the tab's selection.
        async with second.expect_response("**/upstream/app/agentplane.app.AppService/ListThreadDrafts") as listing:
            await second.reload()
        assert (await listing.value).ok
        await expect(second_composer).to_have_value("Independent edit in the second tab")
        await expect(second_drafts).to_have_accessible_name("Drafts (1)")
    finally:
        await second.close()


async def test_history_updates_do_not_reload_thread_metadata(thread_browser: ThreadBrowser) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.locator("nav.agentplane-sidebar").get_by_text("Browser thread", exact=True)).to_be_visible()
    reads: list[str] = []

    def observe(request: Request) -> None:
        path = urlsplit(request.url).path
        if path in (
            "/upstream/app/agentplane.app.AppService/ListThreadMetadata",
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
    thread_browser: ThreadBrowser, store: ThreadHTTP
) -> None:
    page = thread_browser.page
    await thread_browser.start_replay()
    sidebar = page.locator("nav.agentplane-sidebar")
    await expect(sidebar.get_by_text("Browser thread", exact=True)).to_be_visible()
    requests = await page.requests()
    for method, media_type in (
        ("ListThreadMetadata", "application/proto"),
        ("WatchThreadMetadata", "application/connect+proto"),
    ):
        path = f"/upstream/app/agentplane.app.AppService/{method}"
        assert any(
            urlsplit(request.url).path == path
            and request.method == "POST"
            and request.headers.get("content-type") == media_type
            for request in requests
        ), f"missing binary Connect request for {method}"
    (thread,) = await store.list_threads(sandbox=SANDBOX)
    await store.rename(thread.id, "Test rename from another replica")
    await expect(sidebar.get_by_text("Test rename from another replica", exact=True)).to_be_visible()
    await expect(sidebar.get_by_text("Browser thread", exact=True)).to_have_count(0)
    await expect(sidebar.get_by_role("img", name="Turn running", exact=True)).to_be_visible()
    thread_browser.source.attached.active_turn_id = ""
    thread_browser.source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_COMPLETED)
        )
    )
    await expect(sidebar.get_by_role("img", name="Harness attached · ready for input", exact=True)).to_be_visible()
    await expect(
        sidebar.get_by_role("button", name="Archive Test rename from another replica", exact=True)
    ).to_be_enabled()
    await store.archive(thread.id)
    # The thread is open, so the sidebar keeps its row, now offering to unarchive it, though the archived
    # switch is off.
    unarchive = sidebar.get_by_role("button", name="Unarchive Test rename from another replica", exact=True)
    await expect(unarchive).to_be_visible()
    await expect(page.get_by_role("switch", name="Show archived threads", exact=True)).not_to_be_checked()
    await expect(page).to_have_url(f"{thread_browser.ingress.url}/#/threads/{thread.id}")
    await page.screenshot(path=undeclared_outputs_dir() / "sidebar-replica-updates.png")


async def test_archive_closes_session_and_historical_threads_keep_archive_state(
    thread_browser: ThreadBrowser, session_dispatcher: SessionDispatcherClient
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    thread_id = source.session_id
    source.attached.active_turn_id = ""
    completed = source.append(
        event_pb2.Event(
            turn_completed=event_pb2.TurnCompleted(turn_id="test-browser-turn", status=event_pb2.TURN_STATUS_COMPLETED)
        )
    )
    await expect_projected_cursor(page, completed.cursor)

    sidebar = page.locator("nav.agentplane-sidebar")
    archive = sidebar.get_by_role("button", name="Archive Browser thread", exact=True)
    await expect(archive).to_be_enabled()
    await archive.click()
    await expect(
        page.get_by_text(
            "Thread archived. Showing retained thread history; sending and runtime controls are unavailable.",
            exact=True,
        )
    ).to_be_visible()
    response = await rpc(thread_browser.store.http, "dispatcher", "GetSession", {"sessionId": str(thread_id)})
    response.raise_for_status()
    session = response.json()["session"]
    assert session["status"]["archived"] is True
    assert session["status"]["admission"] == "ADMISSION_CLOSED"

    rejected = await rpc(
        thread_browser.store.http,
        "dispatcher",
        "SubmitInput",
        {"sessionId": str(thread_id), "commandId": str(uuid4()), "text": "Test archived input"},
    )
    assert rejected.status_code == 400, rejected.text
    reopen_while_archived = await rpc(
        thread_browser.store.http, "dispatcher", "ReopenSession", {"sessionId": str(thread_id)}
    )
    assert reopen_while_archived.status_code == 400, reopen_while_archived.text

    async with page.expect_response(
        lambda response: response.request.method == "POST" and response.url.endswith("/UnarchiveSession")
    ) as unarchive_response:
        await sidebar.get_by_role("button", name="Unarchive Browser thread", exact=True).click()
    assert (await unarchive_response.value).status == 200
    session_response = await rpc(thread_browser.store.http, "dispatcher", "GetSession", {"sessionId": str(thread_id)})
    session_response.raise_for_status()
    session = session_response.json()["session"]
    assert session["status"].get("archived", False) is False
    assert session["status"]["admission"] == "ADMISSION_CLOSED"
    reopened = await rpc(thread_browser.store.http, "dispatcher", "ReopenSession", {"sessionId": str(thread_id)})
    assert reopened.status_code == 200, reopened.text
    session = reopened.json()["session"]
    assert session["status"].get("archived", False) is False
    assert session["status"]["admission"] == "ADMISSION_OPEN"

    historical_id = await thread_browser.event_logs.seed(SANDBOX, str(uuid4()))
    await thread_browser.history.record(historical_id, source.entries, attached=source.attached)
    await thread_browser.store.rename(historical_id, "Test historical thread")
    archive_historical = await rpc(
        thread_browser.store.http, "dispatcher", "ArchiveHistoricalThread", {"sessionId": str(historical_id)}
    )
    assert archive_historical.status_code == 200, archive_historical.text
    assert archive_historical.json()["thread"] == {"sessionId": str(historical_id), "archived": True}

    sessions = await session_dispatcher.unary(
        session_dispatcher.stub.ListSessions, session_dispatcher_pb2.ListSessionsRequest(limit=100)
    )
    assert str(historical_id) not in {row.session_id for row in sessions.sessions}
    await expect(sidebar.get_by_role("button", name="Unarchive Test historical thread", exact=True)).to_be_hidden()
    await page.goto(f"{thread_browser.ingress.url}/#/threads/{historical_id}")
    await expect(page.get_by_text("Historical Thread · read only", exact=True)).to_be_visible()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect(sidebar.get_by_role("button", name="Unarchive Test historical thread", exact=True)).to_be_visible()
    async with page.expect_response(
        lambda response: response.request.method == "POST" and response.url.endswith("/UnarchiveHistoricalThread")
    ) as historical_unarchive_response:
        await sidebar.get_by_role("button", name="Unarchive Test historical thread", exact=True).click()
    historical_unarchive = await historical_unarchive_response.value
    assert historical_unarchive.status == 200
    assert (
        session_dispatcher_pb2.UnarchiveHistoricalThreadResponse.FromString(
            await historical_unarchive.body()
        ).thread.archived
        is False
    )

    historical_threads = await session_dispatcher.unary(
        session_dispatcher.stub.ListHistoricalThreads, session_dispatcher_pb2.ListHistoricalThreadsRequest(limit=100)
    )
    historical = next(row for row in historical_threads.threads if row.session_id == str(historical_id))
    assert historical.archived is False
    assert await thread_browser.event_logs.events(historical_id, limit=100) == source.entries


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "phone"])
async def test_streaming_message_taller_than_the_viewport_keeps_its_growing_tail_visible(
    review_thread_browser: ThreadBrowser, review_view: VisualPage
) -> None:
    thread_browser = review_thread_browser
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    source.append(
        event_pb2.Event(
            item_completed=event_pb2.ItemCompleted(item_id="test-browser-item", text="Test retained prefix")
        )
    )
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="growing-tail", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    history = page.get_by_role("region", name="Thread history", exact=True)
    for number in range(3):
        paragraphs = "\n\n".join("A paragraph in the growing streaming message. " * 16 for _ in range(8))
        marker = f"Visible streaming end {number}."
        latest = source.append(
            event_pb2.Event(
                text_delta=event_pb2.TextDelta(item_id="growing-tail", text=f"\n\n{paragraphs}\n\n{marker}")
            )
        )
        await expect_projected_cursor(page, latest.cursor)
        await expect(history.get_by_text(marker, exact=True)).to_be_visible()
        await expect(history).to_have_attribute("data-layout-settled", "true")
        assert await history.locator(".ui-markdown").last.evaluate(
            "message => message.getBoundingClientRect().height > message.closest('[aria-label=\"Thread history\"]').clientHeight"
        )
        await expect_history_bottom(page)
    await review_view.capture(label="Following the end of one tall streaming message")


@pytest.mark.parametrize("raw", [False, True], ids=["normal", "raw"])
@pytest.mark.parametrize(
    ("viewport", "resized_viewport"),
    [(DESKTOP, replace(DESKTOP, height=SMALL_MOBILE.height)), (MOBILE, SMALL_MOBILE)],
    ids=["desktop", "phone"],
)
async def test_thread_follows_bottom_until_reader_scrolls_up(
    thread_browser: ThreadBrowser,
    raw: bool,
    viewport: Viewport,
    resized_viewport: Viewport,
    request: pytest.FixtureRequest,
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    if raw:
        await expand_item_evidence(page)
    history = page.get_by_role("region", name="Thread history", exact=True)
    source.append(
        event_pb2.Event(
            item_completed=event_pb2.ItemCompleted(item_id="test-browser-item", text="Test retained prefix")
        )
    )
    # Offscreen cards may stay at the placeholder height (~30 px) until scrolled into view.
    # Even then, supply more than two desktop history viewports (2 × 730 px).
    for number in range(52):
        item_id = f"test-scroll-item-{number}"
        text = f"Test earlier message {number}\n\n" + "A retained paragraph for the reading viewport. " * 8
        source.append(
            event_pb2.Event(
                item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
            )
        )
        source.append(event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id=item_id, text=text)))
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-scroll-tail", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    tail_seed = source.append(
        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-scroll-tail", text="Test tail seed"))
    )
    await expect_projected_cursor(page, tail_seed.cursor)
    await expect(page.get_by_text("Test tail seed", exact=True)).to_have_count(1)
    await page.wait_for_function(
        """() => {
            const area = document.querySelector('[aria-label="Thread history"]');
            return area.scrollHeight > area.clientHeight * 2 &&
                area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
        }"""
    )

    # One existing card grows through several native deltas, without a new message or scroll.
    for number in range(5):
        source.append(
            event_pb2.Event(
                text_delta=event_pb2.TextDelta(
                    item_id="test-scroll-tail", text=f"\n\nTest streaming paragraph {number}"
                )
            )
        )
    await expect(page.get_by_text("Test streaming paragraph 4", exact=True)).to_have_count(1)
    await expect_history_bottom(page)
    await page.set_viewport_size(resized_viewport.size)
    await expect_history_bottom(page)
    await page.screenshot(path=undeclared_outputs_dir() / f"{request.node.name}-following.png")

    await history.hover()
    # The app adopts the reader's position at the gesture's scrollend. Rows entering the window can
    # still load and be re-measured after it, and the scroll correction for a re-measure lands a
    # frame after its commit; capture_reading_anchor samples once two consecutive frames agree.
    gesture = await history.evaluate_handle("area => window.__threadPage.scrollEnded(area)")
    await page.mouse.wheel(0, -600)
    async with asyncio.timeout(30):
        await gesture.evaluate("gesture => gesture.ended")
        reading_anchor = await capture_reading_anchor(history)
    await gesture.dispose()
    updated = source.append(
        event_pb2.Event(
            text_delta=event_pb2.TextDelta(item_id="test-scroll-tail", text="\n\nTest output while reading")
        )
    )
    await expect_projected_cursor(page, updated.cursor)
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-scroll-next", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    completed = source.append(
        event_pb2.Event(
            item_completed=event_pb2.ItemCompleted(item_id="test-scroll-next", text="Test new message while reading")
        )
    )
    await expect_projected_cursor(page, completed.cursor)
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
            const area = message.closest('[aria-label="Thread history"]');
            message.style.minHeight = `${area.scrollHeight}px`;
        }"""
    )
    await frames(page)
    assert await history.evaluate("area => area.scrollTop") > previous_bottom
    await expect_reading_anchor(page, reading_anchor)
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24
    await page.screenshot(path=undeclared_outputs_dir() / f"{request.node.name}-reading.png")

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
    following = source.append(
        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-scroll-tail", text="\n\nTest following again"))
    )
    await expect_projected_cursor(page, following.cursor)
    await expect(page.get_by_text("Test following again", exact=True)).to_have_count(1)
    await expect_history_bottom(page)
    # Increasing the viewport height must keep following too, including browser scroll clamping.
    await page.set_viewport_size(viewport.size)
    await expect_history_bottom(page)
    await page.screenshot(path=undeclared_outputs_dir() / f"{request.node.name}-resumed.png")


@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "phone"])
async def test_a_row_resizing_above_an_upward_scroll_keeps_the_readers_place(thread_browser: ThreadBrowser) -> None:
    page = thread_browser.page
    await thread_browser.start_replay()
    latest = append_items(thread_browser, "scroll-resize", range(40))
    await expect_projected_cursor(page, latest.cursor)
    history = page.get_by_role("region", name="Thread history", exact=True)
    await expect(history).to_have_attribute("data-layout-settled", "true", timeout=30_000)
    await wheel(page, -200)
    await expect(history).to_have_attribute("data-layout-settled", "true", timeout=30_000)
    gesture_distance = 120
    state = await history.evaluate_handle(
        """(area, distance) => {
            const top = area.getBoundingClientRect().top;
            const rows = [...area.querySelectorAll('[data-thread-anchor]')];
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
            "initial => document.querySelector('[aria-label=\"Thread history\"]').scrollTop < initial", arg=initial_top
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
    await expect(history).to_have_attribute("data-layout-settled", "true", timeout=30_000)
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
        f"{outcome}; recent history decisions:\n{await thread_view_marks.recent(page, 60)}"
    )


async def test_a_reader_can_scroll_up_through_an_unsent_message_taller_than_the_view(
    thread_browser: ThreadBrowser,
) -> None:
    page = thread_browser.page
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    lost: asyncio.Queue[Request] = asyncio.Queue()

    async def lose_request(route: Route) -> None:
        lost.put_nowait(route.request)
        await route.abort()

    await route_once(page, DISPATCHER + "SubmitInput", lose_request)
    composer = message_composer(page)
    await composer.fill("\n".join(f"Test unsent line {number}" for number in range(100)))
    await composer.press("Enter")
    async with asyncio.timeout(15):
        await lost.get()
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_be_enabled()
    history = page.get_by_role("region", name="Thread history", exact=True)
    unsent = history.get_by_role("region", name="Input messages", exact=True)
    await expect_history_bottom(page)
    # The unsent message waits below the last history row, so the reader scrolls through the tail alone.
    assert await unsent.evaluate(
        "tail => tail.offsetHeight > tail.closest('[aria-label=\"Thread history\"]').clientHeight + 400"
    )

    await wheel(page, -300)
    await expect(history).to_have_attribute("data-scroll-mode", "reading")
    await expect(history).to_have_attribute("data-layout-settled", "true")
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24
    extent = await history.evaluate("area => area.scrollHeight")
    async with holding_still(page, unsent):
        appended = append_items(thread_browser, "unsent-tail-reader", range(1))
        await expect_projected_cursor(page, appended.cursor)
        await page.wait_for_function(
            "extent => document.querySelector('[aria-label=\"Thread history\"]').scrollHeight > extent", arg=extent
        )


async def test_small_upward_scroll_stays_detached_when_tail_streams(thread_browser: ThreadBrowser) -> None:
    """A streamed update during a slow, sub-slack mouse scroll must not reattach following."""
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    for number in range(18):
        item_id = f"slow-scroll-item-{number}"
        source.append(
            event_pb2.Event(
                item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
            )
        )
        latest = source.append(
            event_pb2.Event(
                item_completed=event_pb2.ItemCompleted(
                    item_id=item_id, text=f"Earlier message {number}. " + "A retained paragraph. " * 8
                )
            )
        )
    await expect_projected_cursor(page, latest.cursor)
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="slow-scroll-tail", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    tail = source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="slow-scroll-tail", text="Tail seed")))
    await expect_projected_cursor(page, tail.cursor)

    history = page.get_by_role("region", name="Thread history", exact=True)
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
                const area = document.querySelector('[aria-label="Thread history"]');
                const gap = area.scrollHeight - area.scrollTop - area.clientHeight;
                return area.scrollTop < initial && gap > 0 && gap < 24;
            }""",
            arg=initial_scroll_top,
        )

        tail_markdown = history.locator(".ui-markdown").last
        previous_height = await tail_markdown.evaluate("message => message.getBoundingClientRect().height")
        updated = source.append(
            event_pb2.Event(
                text_delta=event_pb2.TextDelta(
                    item_id="slow-scroll-tail",
                    text="\n\nSmall-scroll stream update\n\n" + "Streaming continuation. " * 240,
                )
            )
        )
        await expect_projected_cursor(page, updated.cursor)
        await expect(page.get_by_text("Small-scroll stream update", exact=True)).to_have_count(1)
        await page.wait_for_function(
            """previous => {
                const messages = document.querySelectorAll('[aria-label="Thread history"] .ui-markdown');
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


def append_tool_call(thread_browser: ThreadBrowser, name: str) -> event_log_pb2.EventEntry:
    """A finished `Bash` call whose command and output are each taller than their clamps."""
    item_id = f"resize-tool-{name}"
    arguments = {
        "command": "\n".join(f"echo command line {number}" for number in range(24)),
        "description": f"Run tool {name}",
    }
    source = thread_browser.source
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_TOOL_CALL, tool_name="Bash")
        )
    )
    source.append(
        event_pb2.Event(tool_arguments=event_pb2.ToolArguments(item_id=item_id, arguments_json=json.dumps(arguments)))
    )
    output = "\n".join(f"output line {number}" for number in range(60))
    return source.append(
        event_pb2.Event(
            item_completed=event_pb2.ItemCompleted(
                item_id=item_id, tool=event_pb2.ToolResult(output=output, succeeded=True)
            )
        )
    )


async def append_run_among_rows(thread_browser: ThreadBrowser, *, below: int) -> None:
    """Reading rows, a run of three finished tool calls, then `below` more rows, all in the thread."""
    await thread_browser.start_replay()
    await expect(thread_browser.page.get_by_text("Test retained prefix", exact=True)).to_be_visible(timeout=30_000)
    append_items(thread_browser, "above", range(25))
    for name in ("a", "b", "c"):
        latest = append_tool_call(thread_browser, name)
    if below:
        latest = append_items(thread_browser, "below", range(below))
    await expect_projected_cursor(thread_browser.page, latest.cursor)
    # The rows are in before their text is, and each grows when its text arrives.
    await expect(thread_browser.page.get_by_role("region", name="Thread history", exact=True)).to_have_attribute(
        "data-layout-settled", "true", timeout=30_000
    )


@asynccontextmanager
async def output_streaming_in(thread_browser: ThreadBrowser) -> AsyncIterator[tuple[list[int], asyncio.Event]]:
    """Stream tail output while the block runs; yield projected cursors and a three-update event."""
    source, page = thread_browser.source, thread_browser.page
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(
                item_id="resize-live", kind=event_pb2.ITEM_KIND_TOOL_CALL, tool_name="Bash"
            )
        )
    )
    source.append(
        event_pb2.Event(
            tool_arguments=event_pb2.ToolArguments(
                item_id="resize-live", arguments_json=json.dumps({"command": "tail -f /var/log/test.log"})
            )
        )
    )
    delivered: list[int] = []
    three_delivered = asyncio.Event()

    async def stream() -> None:
        while True:
            entry = source.append(
                event_pb2.Event(
                    tool_output_delta=event_pb2.ToolOutputDelta(
                        item_id="resize-live", text=f"streamed line {len(delivered)}\n"
                    )
                )
            )
            await expect_projected_cursor(page, entry.cursor)
            delivered.append(entry.cursor)
            if len(delivered) >= 3:
                three_delivered.set()

    async with asyncio.TaskGroup() as tasks:
        streaming = tasks.create_task(stream(), name="thread-output-stream")
        try:
            yield delivered, three_delivered
        finally:
            streaming.cancel()


async def test_the_history_is_not_settled_while_a_row_is_still_loading_its_text(thread_browser: ThreadBrowser) -> None:
    """A row is in before its text and grows when the text arrives, so a history that said it had
    settled in between would move its rows after saying they were at rest."""
    page = thread_browser.page
    await page.set_viewport_size(MOBILE.size)
    release = asyncio.Event()

    async def hold_text(route: Route) -> None:
        await release.wait()
        await route.continue_()

    await page.route("**/sync/chunks/**", hold_text)
    try:
        thread_browser.opened.replay.set()
        history = page.get_by_role("region", name="Thread history", exact=True)
        loading = history.get_by_text("Loading complete revision…")
        await expect(loading.first).to_be_visible(timeout=30_000)
        # Many times the frames a layout that waits for nothing needs to settle.
        for _ in range(15):
            await frames(page)
        await expect(history).to_have_attribute("data-layout-settled", "false")
        release.set()
        await expect(history).to_have_attribute("data-layout-settled", "true", timeout=30_000)
        await expect(loading).to_have_count(0)
    finally:
        release.set()
        await page.unroute("**/sync/chunks/**", hold_text)


async def test_opening_a_call_while_output_streams_in_keeps_it_collapsible(thread_browser: ThreadBrowser) -> None:
    page = thread_browser.page
    await append_run_among_rows(thread_browser, below=40)
    history = page.get_by_role("region", name="Thread history", exact=True)
    run = history.locator("[data-thread-anchor]").filter(has_text="3 tool calls")
    await read_at(page, run, 0.1)

    call, card = tool_call_in(run, "a")
    show_all = call.get_by_role("button", name="Show all 60 lines")
    async with output_streaming_in(thread_browser) as (delivered, three_delivered):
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
@pytest.mark.parametrize("viewport", [DESKTOP, MOBILE], ids=["desktop", "phone"])
async def test_a_reader_away_from_the_end_of_a_live_thread_can_jump_back_to_it(
    thread_browser: ThreadBrowser, leaving: str, request: pytest.FixtureRequest
) -> None:
    """The thread is running. A reader who has left its end, by scrolling up or by opening a row that
    grew past the view, is shown that they are not following it; one click returns to the end, and
    following resumes."""
    page = thread_browser.page
    await append_run_among_rows(thread_browser, below=8)
    history = page.get_by_role("region", name="Thread history", exact=True)
    jump = page.get_by_role("button", name="Jump to latest")
    await expect_history_bottom(page)
    await expect(jump).to_have_count(0)

    if leaving == "opening a row":
        await (
            history.locator("[data-thread-anchor]")
            .filter(has_text="3 tool calls")
            .locator(".ui-disclosure-summary")
            .first.click()
        )
    else:
        await wheel(page, -1500)
    await expect(jump).to_be_visible()
    # Events keep arriving; the reader is not carried along.
    latest = append_items(thread_browser, "arriving", range(3))
    await expect_projected_cursor(page, latest.cursor)
    assert await history.evaluate("area => area.scrollHeight - area.clientHeight - area.scrollTop") > 24
    await page.screenshot(path=undeclared_outputs_dir() / f"{request.node.name}-away.png")

    await jump.click()
    await expect_history_bottom(page)
    await expect(jump).to_have_count(0)
    latest = append_items(thread_browser, "following-again", range(3, 6))
    await expect_projected_cursor(page, latest.cursor)
    await expect_history_bottom(page)


async def expect_archived_events(
    event_logs: SessionHistory, thread_id: UUID, expected: list[event_log_pb2.EventEntry]
) -> list[event_log_pb2.EventEntry]:
    async with asyncio.timeout(15):
        while True:
            events = await event_logs.events(thread_id, limit=100)
            if events == expected:
                return events
            await asyncio.sleep(0.01)


async def expect_history_bottom(page: Page) -> None:
    try:
        await page.wait_for_function(
            """() => {
                const area = document.querySelector('[aria-label="Thread history"]');
                return area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
            }"""
        )
    except PlaywrightTimeoutError:
        raise AssertionError(
            f"the history never reached its bottom; its last events:\n{await thread_view_marks.recent(page, 60)}"
        ) from None


@pytest.mark.parametrize(("viewport", "raw"), [(DESKTOP, False), (MOBILE, True)], ids=["desktop-normal", "phone-raw"])
async def test_failed_turn_preserves_confirmed_input_and_allows_another_turn(
    thread_browser: ThreadBrowser, raw: bool, request: pytest.FixtureRequest
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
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
        (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
        await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)
        lifecycle = page.locator(f'[data-thread-anchor="{failed.cursor}"]')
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
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    archived = await thread_browser.event_logs.events(thread.id, limit=100)
    assert archived == source.entries
    assert [entry.event.command_admitted.command for entry in archived if entry.event.HasField("command_admitted")] == [
        command,
        following,
    ]


@pytest.mark.parametrize("outcome", ["failed", "noop"])
async def test_settled_command_reason_survives_leaving_the_tail_and_reload(
    thread_browser: ThreadBrowser, outcome: str
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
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
        await expect(row).to_have_count(1)
        await expect(row.get_by_text(submitted, exact=True)).to_be_visible()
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
    await details_button.evaluate("trigger => window.__threadPage.escapeAsDropdownMounts(trigger)")
    await expect(details).to_have_count(0)
    await expect(details_button).to_be_focused()
    assert source.runner.commands.empty()


@pytest.mark.parametrize(
    ("viewport", "viewport_name"), [(DESKTOP, "desktop"), (MOBILE, "phone")], ids=["desktop", "phone"]
)
async def test_browser_sends_a_command_and_transitions_its_message_to_confirmed_input(
    review_thread_browser: ThreadBrowser, review_view: VisualPage, viewport_name: str
) -> None:
    thread_browser = review_thread_browser
    page, source = thread_browser.page, thread_browser.source
    uuid_namespace = {"desktop": "83", "phone": "84"}[viewport_name]
    # Composer draft revisions are command IDs, so pin its writer UUID sequence before mounting.
    await page.add_init_script(
        """(() => {
            const uuidNamespace = __UUID_NAMESPACE__;
            const sequenceKey = `agentplane-test-thread-browser-uuid-sequence:${uuidNamespace}`;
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
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    command_id = f"{uuid_namespace}000001-0000-8000-8000-000000000000"
    composer = message_composer(page)
    await composer.fill("Test input from the real browser")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    assert command.command_id == command_id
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
    review_thread_browser: ThreadBrowser,
    review_view: VisualPage,
    viewport_name: str,
    sandbox: SandboxCluster,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    thread_browser = review_thread_browser
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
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
            """async ([thread, ids]) => {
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
                            const req = tx.objectStore(table).count([thread, id]);
                            req.onsuccess = () => resolve(req.result);
                            req.onerror = () => reject(req.error);
                        })
                    )));
                    return counts.every(n => n === 0);
                } finally { db.close(); }
            }""",
            [str(thread.id), ids],
        )
        # Restart across deletion so Dispatcher sees the removed Environment before it
        # can attempt delivery against an incarnation that is still stopping.
        await gateway_service.restart(while_stopped=sandbox.remove_sandbox)
        await page.reload()
        for command_id, original in zip(ids, originals, strict=True):
            row = page.locator(f'[data-command-id="{command_id}"]')
            await expect(row).to_have_count(1)
            await expect(row.get_by_text(original, exact=True)).to_be_visible()
            dismiss = row.get_by_role("button", name=f"Dismiss delivery issue for command {command_id}")
            if command_id == ids[0]:
                await expect(row.get_by_role("button", name="Outcome unknown · delivery details")).to_be_visible()
                await expect(dismiss).to_be_visible()
            else:
                await expect(
                    row.get_by_role("status", name="Queued in Dispatcher · waiting for runner")
                ).to_be_visible()
                await expect(dismiss).to_have_count(0)
        await review_view.capture(label=f"Transferred command delivery after reload on {viewport_name}")
        assert attempted.empty()
        assert source.runner.commands.empty()
    finally:
        release.set()


def _posted_input(request: Request) -> command_pb2.Command:
    assert request.post_data_buffer is not None
    body = session_dispatcher_pb2.SubmitInputRequest.FromString(request.post_data_buffer)
    assert body.session_id
    return command_pb2.Command(command_id=body.command_id, submit_input=command_pb2.SubmitInput(text=body.text))


async def test_reload_redelivers_an_unsaved_command_with_its_original_identity(thread_browser: ThreadBrowser) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    intercepted: asyncio.Queue[Request] = asyncio.Queue()

    async def lose_request(route: Route) -> None:
        intercepted.put_nowait(route.request)
        await route.abort()

    await route_once(page, DISPATCHER + "SubmitInput", lose_request)
    await message_composer(page).fill("Test input retained across an unsent request")
    # History can render before the thread accepts commands. Clicking waits for Send to be enabled.
    await page.get_by_role("button", name="Send", exact=True).click()
    async with asyncio.timeout(15):
        original = await intercepted.get()
    assert original.post_data_buffer is not None
    command = _posted_input(original)
    assert command.command_id
    assert command.submit_input.text == "Test input retained across an unsent request"
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_be_enabled()
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    assert await thread_browser.event_logs.last_cursor(thread.id) == 4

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
        for entry in await thread_browser.event_logs.events(thread.id, limit=100)
        if entry.event.HasField("command_admitted")
    ]
    assert admissions == [command]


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
        # independent app archival and Electric synchronization continue.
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


async def test_streamed_admission_survives_a_lost_http_reply_and_reload(thread_browser: ThreadBrowser) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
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
        (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
        await expect_pending_message_bubble(page, command.submit_input.text)
        archived = await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)
        (admission,) = (entry for entry in archived if entry.event.command_admitted.command == command)

        async with page.expect_event("requestfailed", predicate=lambda request: request.url == response.url):
            drop_reply.set()
        await expect_pending_message_bubble(page, command.submit_input.text)
        await expect(page.locator('[data-stage="local"]')).to_have_count(0)
        await page.reload()
        # Document load can finish before the new Thread projection includes the admission.
        await expect_projected_cursor(page, admission.cursor)
        await expect_pending_message_bubble(page, command.submit_input.text)
        await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)


async def test_lost_runner_receipt_reconciles_from_thread_without_retry(thread_browser: ThreadBrowser) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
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
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    archived = await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)
    (admission,) = (entry for entry in archived if entry.event.command_admitted.command == original)
    await expect_pending_message_bubble(page, original.submit_input.text)
    await expect(page.locator('[data-stage="unconfirmed"]')).to_have_count(0)
    await expect(page.get_by_role("button", name="Retry", exact=True)).to_have_count(0)
    await page.reload()
    await expect_projected_cursor(page, admission.cursor)
    await expect_pending_message_bubble(page, original.submit_input.text)
    assert source.runner.commands.empty()


async def test_unconfirmed_command_retries_with_same_identity_then_reconciles(thread_browser: ThreadBrowser) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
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
        (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
        archived = await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)
        assert any(
            entry.event.HasField("command_admitted") and entry.event.command_admitted.command == original
            for entry in archived
        )
        await expect(bubble.locator('[data-stage="unconfirmed"]')).to_have_count(0)
    finally:
        await page.unroute_all(behavior="wait")


async def click_evidence(scope: Locator) -> None:
    """Click the Evidence toggle under `scope` the way a reader reaches it: it shows while its item is hovered."""
    toggle = scope.locator(".transcript-inspection-toggle")
    await toggle.locator("xpath=ancestor::*[contains(@class, 'transcript-inspection-owner')][1]").hover()
    await toggle.click()


async def expand_item_evidence(page: Page) -> None:
    await click_evidence(page.locator('[data-thread-anchor="3"]'))


async def open_debug_history(page: Page) -> None:
    """Debug history lives in the composer's overflow menu, not a standalone button."""
    await page.get_by_role("button", name="More", exact=True).click()
    await page.get_by_role("menuitem", name="Debug history", exact=True).click()


@pytest.mark.parametrize("replay_after", [4])
async def test_unobserved_committed_admission_reconciles_once_after_reload(thread_browser: ThreadBrowser) -> None:
    page, source, app = thread_browser.page, thread_browser.source, thread_browser.app
    await thread_browser.start_replay()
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
        (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
        assert await thread_browser.event_logs.events(thread.id, limit=100) == source.entries

        async with page.expect_event("requestfailed", predicate=lambda request: request.url == response.url):
            drop_reply.set()
        pending = page.get_by_role("region", name="Input messages")
        await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
        # The committed receipt is lost, and replay is held, so reload must recover the same command
        # from Dispatcher.
        await expect(pending.locator('[data-stage="unconfirmed"]')).to_be_visible()
        await expect(page.locator('.transcript-user-bubble[data-message-phase="local"]')).to_have_count(1)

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
        await expect(page.locator("[data-thread-catchup]")).to_be_visible()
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
        archived = await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)
        assert [entry for entry in archived if entry.event.HasField("command_admitted")] == [admission]


@pytest.mark.parametrize("replay_after", [4])
async def test_http_admission_ahead_of_replay_does_not_skip_earlier_events(thread_browser: ThreadBrowser) -> None:
    page, source, app = thread_browser.page, thread_browser.source, thread_browser.app
    await thread_browser.start_replay()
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
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)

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
    await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)


@pytest.mark.parametrize("replay_after", [4])
async def test_electric_reconnects_unconfirmed_command_without_reloading(thread_browser: ThreadBrowser) -> None:
    page, source, app = thread_browser.page, thread_browser.source, thread_browser.app
    await thread_browser.start_replay()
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
            await composer.fill("Test input pending across Electric reconnect")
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
            # The lost reply leaves the admission unconfirmed until the thread's history shows it.
            await expect(pending.locator('[data-stage="unconfirmed"]')).to_be_visible()

            # Interrupt real shape delivery. The published Electric client must retry its own
            # handle/offset, without a document reload or an Agentplane event replay reducer.
            async with page.expect_request(lambda request: "/sync/entities?" in request.url) as reconnecting:
                app.disconnect_replay()
                for text in (" and disconnected delta A", " and disconnected delta B"):
                    source.append(
                        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=text))
                    )
            reconnect = await reconnecting.value
            continuation = parse_qs(urlsplit(reconnect.url).query)
            assert continuation["handle"]
            assert continuation["offset"] != ["-1"]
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
            source.confirm_input(command, message_id="test-input-after-electric-reconnect")
            await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(
                command.submit_input.text
            )
            await expect(pending).to_have_count(0)
            assert await document.evaluate("original => original === document")
            assert len(submissions) == 1
            assert source.runner.commands.empty()
            (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
            await expect_archived_events(thread_browser.event_logs, thread.id, source.entries)
    finally:
        await document.dispose()


async def test_terminal_shape_error_keeps_rows_and_follows_on_from_where_it_stopped(
    thread_browser: ThreadBrowser,
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    composer = message_composer(page)
    await composer.fill("Command retained across terminal shape error")
    await composer.press("Enter")
    async with asyncio.timeout(15):
        command = await source.runner.commands.get()
    pending = page.get_by_role("region", name="Input messages")
    await expect_pending_message_bubble(page, command.submit_input.text)

    async def terminal_shape_error(route: Route) -> None:
        await route.fulfill(status=400, content_type="text/plain", body="shape rejected")

    await route_once(page, "**/sync/entities?*", terminal_shape_error)
    try:
        # No click recovers it: the window reopens its log, by itself, at the position it had read through.
        async with page.expect_response(
            lambda response: (
                "/sync/entities?" in response.url
                and "handle=" in response.url
                and "offset=now" not in response.url
                and response.status == 200
            )
        ):
            # Dropping the connection ends the live SSE response; the client's reconnect is the one
            # the route answers.
            async with page.expect_response(
                lambda response: "/sync/entities?" in response.url and response.status == 400
            ):
                await thread_browser.ingress.drop_connections()
            stopped = page.get_by_role("alert").filter(has_text="Thread synchronization stopped:")
            await expect(stopped).to_be_visible()
            await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
            await expect_pending_message_bubble(page, command.submit_input.text)
        await expect(page.get_by_text("Thread synchronization stopped:", exact=False)).to_have_count(0)
        await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
        await expect_pending_message_bubble(page, command.submit_input.text)
        source.confirm_input(command, message_id="test-command-after-terminal-shape-refresh")
        await expect(page.locator(".transcript-user-bubble .transcript-verbatim")).to_have_text(
            command.submit_input.text
        )
        await expect(pending).to_have_count(0)
    finally:
        await page.unroute("**/sync/entities?*", terminal_shape_error)


async def test_thread_says_it_is_reconnecting_while_electric_retries_a_dropped_connection(
    thread_browser: ThreadBrowser,
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    # The sidebar's first snapshot can arrive after the open thread has rendered its retained prefix.
    await expect(page.locator("nav.agentplane-sidebar").get_by_text("Browser thread", exact=True)).to_be_visible()
    # Electric's connection is separate from the shared Threads snapshot. Its indicator
    # reports the outage, while both dots use the same Threads verdict (not an Electric-specific label).
    indicator = page.get_by_role("img", name=re.compile(r"\bThread: reconnecting since "))
    await expect(indicator).to_have_count(0)

    marks = page.locator(".agentplane-thread-status-mark")
    await expect(marks).to_have_count(2)
    last = await marks.first.get_attribute("aria-label")
    assert last

    await page.context.set_offline(True)
    await thread_browser.ingress.drop_connections()
    await expect(indicator).to_be_visible(timeout=15_000)
    last_seen = page.get_by_role("img", name=f"Last seen: {last} · waiting for current Session activity", exact=True)
    await expect(last_seen).to_have_count(2)
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()

    await page.context.set_offline(False)
    await expect(indicator).to_have_count(0, timeout=35_000)
    await expect(last_seen).to_have_count(0)
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=" and reconnected")))
    await expect(page.get_by_text("Test retained prefix and reconnected", exact=True)).to_be_visible()


async def test_ahead_snapshot_is_not_a_thread_or_effective_model(thread_browser: ThreadBrowser) -> None:
    page = thread_browser.page
    await expect(page.get_by_role("status")).to_have_text("Loading thread…")
    await expect(page.locator('[aria-label="Model"]:enabled')).to_have_count(0)
    composer = message_composer(page)
    await expect(composer).to_be_editable()
    await composer.fill("Draft while the thread loads")
    await expect(page.get_by_role("button", name="Send", exact=True)).to_be_disabled()
    await expect(page.locator('[aria-label="Interrupt"]:enabled')).to_have_count(0)
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(0)
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    assert await thread_browser.event_logs.last_cursor(thread.id) == 0

    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect(page.get_by_role("status")).to_have_count(0)
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_have_value("Test Model Before")
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_enabled()
    await expect(composer).to_have_value("Draft while the thread loads")
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_enabled()
    assert await thread_browser.event_logs.events(thread.id, limit=100) == thread_browser.source.entries


async def test_an_unfoldable_suffix_stops_browser_without_replacing_verified_history(
    thread_browser: ThreadBrowser,
) -> None:
    page, source = thread_browser.page, thread_browser.source
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_enabled()

    # An observation the fold does not model: retained, but the fold stops before it.
    source.append(event_pb2.Event())

    await expect(page.get_by_role("alert")).to_contain_text("Session history projection stalled")
    await expect(page.get_by_role("alert")).to_contain_text("Showing verified history through event 4")
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_disabled()
    await expect(message_composer(page)).to_be_enabled()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    (thread,) = await thread_browser.store.list_threads(sandbox=SANDBOX)
    assert await thread_browser.event_logs.last_cursor(thread.id) == 4


async def test_unknown_projection_failure_keeps_verified_history_and_stops_browser(
    thread_browser: ThreadBrowser,
) -> None:
    page, source, store = thread_browser.page, thread_browser.source, thread_browser.store
    await thread_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    composer = message_composer(page)
    draft = "Retained draft while projection failure is reported"
    await composer.fill(draft)

    # This models only the persisted result of a batch-wide projection failure. The real
    # PostgreSQL/Electric/Chromium path must render it; no malformed native event is simulated.
    (thread,) = await store.list_threads(sandbox=SANDBOX)
    async with thread_browser.history.sessions() as session, session.begin():
        await thread_browser.history.fence_fold(session, thread.id)
        checkpoint = await session.get(ThreadCheckpoint, thread.id)
        assert checkpoint is not None
        view = await session.get(ThreadEntity, (thread.id, checkpoint.projection_epoch, "view_state", "current"))
        assert view is not None
        feed = await session.get(ThreadHistorySummary, thread.id)
        assert feed is not None
        entity = thread_entity_from_record(view)
        operational = entity.view_state.operational
        operational.status = history_service_pb2.THREAD_FEED_STATUS_FAILED
        operational.last_verified_cursor = checkpoint.through_cursor
        operational.feed_error.message = "batch-wide projection invariant failed"
        view.state = thread_entity_state_bytes(entity)
        feed.end = {"message": "batch-wide projection invariant failed"}
        await session.execute(select(func.pg_notify(Channel.SUMMARIES, "")))

    failure = page.get_by_role("alert")
    await expect(failure).to_contain_text("Projection failed: batch-wide projection invariant failed.")
    await expect(failure).to_contain_text("Showing verified history through event 4.")
    await expect(failure).not_to_contain_text("Rejected event")
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
    await expect(composer).to_have_value(draft)
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_disabled()
    await expect(composer).to_be_enabled()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    await page.screenshot(path=undeclared_outputs_dir() / "unknown-projection-failure-retained.png")

    await page.reload()
    await expect(failure).to_contain_text("Projection failed: batch-wide projection invariant failed.")
    await expect(failure).to_contain_text("Showing verified history through event 4.")
    await expect(failure).not_to_contain_text("Rejected event")
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_have_count(1)
    await expect(page.get_by_role("combobox", name="Model", exact=True)).to_be_disabled()
    await expect(composer).to_be_enabled()
    await expect(page.get_by_role("button", name="Interrupt", exact=True)).to_be_disabled()
    assert await thread_browser.event_logs.events(thread.id, limit=100) == source.entries


if __name__ == "__main__":
    pytest_bazel.main()
