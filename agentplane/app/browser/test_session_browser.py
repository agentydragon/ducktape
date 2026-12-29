"""The built SPA follows History's Events through the real app, over real HTTP/2 in Chromium.

Only the upstream runner protocol source and Kubernetes/auth boundaries are controlled. Browser
fetch and its streams, rendering, and page reload are not replaced by the visual harness's mocks.
"""

import asyncio
import json
import re
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from functools import partial
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit
from uuid import UUID, uuid4

import grpc
import pytest
import pytest_bazel
from google.protobuf import json_format
from kubernetes_asyncio import client as k8s_client
from playwright.async_api import APIResponse, Locator, Page, Request, Response, Route, expect
from python.runfiles import Runfiles

from agentplane.app.api import app_service_pb2
from agentplane.app.testing import session_view_marks
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.history_requests import older_page_bound, window_read
from agentplane.app.testing.http2_proxy import Ingress
from agentplane.app.testing.replication_source import ENVIRONMENT, SESSION, ReplicationSource
from agentplane.app.testing.session_browser import (
    BrowserApp,
    SessionBrowser,
    append_items,
    create_browser_session,
    message_composer,
    scripted_runner,
)
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.api import environment_service_pb2, environment_service_pb2_grpc
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.frontend.sessions.testing.history_interactions import (
    expect_history_bottom,
    expect_projected_cursor,
    frames,
)
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.net.peertls.config import APP_URI
from agentplane.proto import command_pb2, event_log_pb2, event_pb2
from agentplane.testing.retry import assertion_attempts
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.viewports import DESKTOP, MOBILE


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


DISPATCHER = "**/upstream/dispatcher/agentplane.runner_gateway.dispatcher.SessionDispatcherService/"
HISTORY = "**/upstream/history/agentplane.history_service.HistoryService/"


def dispatched_command_id(body: bytes) -> str:
    return session_dispatcher_pb2.SubmitInputResponse.FromString(body).dispatch.command_id


def reads_session(request: Request, session: UUID) -> bool:
    """Whether `request` is a History read of `session`'s window."""
    read = window_read(request)
    return read is not None and read.session_id == str(session)


def opens_window(request: Request, session: UUID) -> bool:
    """Whether `request` opens `session`'s window, or resumes the one retained for it."""
    read = window_read(request)
    return isinstance(
        read, history_service_pb2.ListSessionTurnsRequest | history_service_pb2.FollowSessionRequest
    ) and read.session_id == str(session)


def follows(requests: list[Request]) -> list[history_service_pb2.FollowSessionRequest]:
    return [
        read
        for request in requests
        if isinstance(read := window_read(request), history_service_pb2.FollowSessionRequest)
    ]


def body_reads(requests: list[Request]) -> list[history_service_pb2.BodyRead]:
    """The bodies `requests` read whole."""
    return [
        body
        for request in requests
        if isinstance(read := window_read(request), history_service_pb2.ReadEventBodiesRequest)
        for body in read.reads
    ]


def side_reads(requests: list[Request]) -> list[Request]:
    """`requests` that read History beside a window's stream: older pages, items, commands and whole bodies."""
    return [
        request
        for request in requests
        if isinstance(
            window_read(request),
            history_service_pb2.ReadSessionEventsRequest | history_service_pb2.ReadEventBodiesRequest,
        )
    ]


def recording_requests(page: Page) -> list[Request]:
    """Every request the page makes from now on."""
    requests: list[Request] = []

    # Playwright cannot register a builtin method such as `list.append` as a handler.
    def record(request: Request) -> None:
        requests.append(request)

    page.on("request", record)
    return requests


@pytest.fixture
async def review_session_browser(
    review_view: VisualPage, open_session_browser: Callable[[Page], AbstractAsyncContextManager[SessionBrowser]]
) -> AsyncIterator[SessionBrowser]:
    # The wrapper exists before the shared session logs in or navigates.
    async with open_session_browser(review_view.page) as browser:
        yield browser


async def test_retained_volume_lifecycle_over_binary_connect(
    browser_app: BrowserApp, page: Page, environment: EnvironmentCluster, gateway_service: DispatcherProcess
) -> None:
    peer = gateway_service.environment_service
    async with grpc.aio.secure_channel(peer.target, peer.channel_credentials(APP_URI)) as channel:
        await environment_service_pb2_grpc.EnvironmentServiceStub(channel).CreateStoragePool(
            environment_service_pb2.CreateStoragePoolRequest(
                name="builds",
                idempotency_key="retained-volume-test",
                spec=environment_service_pb2.StoragePoolSpec(
                    kubernetes=environment_service_pb2.KubernetesStoragePool(storage_class="test-storage")
                ),
            )
        )
    prefix = "**/upstream/environments/agentplane.environments.v1.EnvironmentService/"

    def check_binary(response: Response, content_type: str = "application/proto") -> None:
        assert response.ok, response.status
        assert response.request.method == "POST"
        assert response.request.headers["content-type"] == content_type
        assert response.headers["content-type"] == content_type

    async with browser_app as (app, ingress):
        await app.login(page)
        async with page.expect_response(prefix + "WatchVolumes") as watching:
            await page.goto(f"{ingress.url}/#/environments")
        check_binary(await watching.value, "application/connect+proto")
        allocation = page.locator("details").filter(has=page.locator('summary:text-is("Create volume")'))
        await allocation.locator("summary").click()
        await allocation.get_by_role("combobox", name="Storage pool", exact=True).click()
        await page.get_by_role("option", name="builds", exact=True).click()
        async with page.expect_response(prefix + "CreateVolume") as creating:
            await allocation.locator("button").filter(has_text="Create volume").click()
        check_binary(await creating.value)

        await page.goto(f"{ingress.url}/#/volumes")
        pools = page.get_by_role("table", name="Storage pools")
        await expect(pools.get_by_role("row").filter(has_text="builds")).to_contain_text("10.0 GiB")
        row = page.get_by_role("table", name="Retained volumes").get_by_role("row").filter(has_text="test-storage")
        await expect(row).to_contain_text("builds")
        await row.get_by_role("button", name="Delete volume").click()
        async with page.expect_response(prefix + "DeleteVolume") as deleting:
            await page.get_by_role("dialog").get_by_role("button", name="Delete volume", exact=True).click()
        # The test API server adds PVC protection but runs no controller to release an unused claim.
        result = await deleting.value
        assert result.status == 503
        assert (await result.json())["code"] == "unavailable"
        retry = row.get_by_role("button", name="Retry deleting volume")
        await expect(retry).to_be_visible()
        core = k8s_client.CoreV1Api(environment.server.api)
        claims = await core.list_namespaced_persistent_volume_claim(environment.namespace)
        (claim,) = [item for item in claims.items if item.spec.storage_class_name == "test-storage"]
        assert claim.metadata.deletion_timestamp is not None
        assert claim.spec.storage_class_name == "test-storage"
        claim.metadata.finalizers.remove("kubernetes.io/pvc-protection")
        await core.replace_namespaced_persistent_volume_claim(claim.metadata.name, environment.namespace, claim)

        await retry.click()
        async with page.expect_response(prefix + "DeleteVolume") as retrying:
            await page.get_by_role("dialog").get_by_role("button", name="Delete volume", exact=True).click()
        check_binary(await retrying.value)
        await expect(page.get_by_text("No retained volumes.", exact=True)).to_be_visible()
        await expect(pools.get_by_role("row").filter(has_text="builds")).to_contain_text("0 B")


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


async def _seed_navigation_sessions(
    event_logs: SessionHistory,
    history: History,
    store: SessionHTTP,
    session_dispatcher: SessionDispatcherClient,
    environment: EnvironmentCluster,
    *,
    count: int,
) -> tuple[list[UUID], list[ReplicationSource]]:
    """Sessions of 130 messages, ten to a turn, "Session N message M", named "Test navigation session N".

    A session opens on the newest turns holding at least 90 messages: messages 129 down to 40.
    """
    sessions: list[UUID] = []
    sources: list[ReplicationSource] = []
    for number in range(count):
        source = ReplicationSource(environment_uid=environment.uid)
        source.attached.session_id = f"test-navigation-session-{number}"
        source.append(event_pb2.Event(harness_started=event_pb2.HarnessStarted(pid=123)))
        for index in range(130):
            if index % 10 == 0:
                if index:
                    source.append(
                        event_pb2.Event(
                            turn_completed=event_pb2.TurnCompleted(
                                turn_id=f"test-navigation-turn-{index - 10}", status=event_pb2.TURN_STATUS_COMPLETED
                            )
                        )
                    )
                source.append(
                    event_pb2.Event(turn_started=event_pb2.TurnStarted(turn_id=f"test-navigation-turn-{index}"))
                )
            item_id = f"test-navigation-item-{index}"
            source.append(
                event_pb2.Event(
                    item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
                )
            )
            source.append(
                event_pb2.Event(
                    item_completed=event_pb2.ItemCompleted(item_id=item_id, text=f"Session {number} message {index}")
                )
            )
        session = await event_logs.seed(ENVIRONMENT, source.attached.session_id)
        await create_browser_session(session_dispatcher, session, source, environment)
        await history.set_attached(session, source.attached)
        await history.record(session, source.entries)
        await store.rename(session, f"Test navigation session {number}")
        sessions.append(session)
        sources.append(source)
    return sessions, sources


type Navigation = tuple[list[UUID], list[ReplicationSource], Ingress]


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


def cache_probe() -> Path:
    return Runfiles.CreateOrRaise().root() / "ducktape/agentplane/frontend/sessions/testing/bundled/cache_probe.js"


async def install_cache_probe(page: Page) -> None:
    await page.add_init_script(path=cache_probe())


async def wait_until_cached(page: Page, session_id: str, through: int) -> None:
    """Wait for the Session's saved Events to reach `through`."""
    try:
        await wait_for_async_function(
            page, "args => window.cacheProbe.populated(args)", {"sessionId": session_id, "through": through}
        )
    except TimeoutError:
        saved = await page.evaluate("session_id => window.cacheProbe.saved(session_id)", session_id)
        raise AssertionError(f"The Session cache never reached the seeded tail: {saved=}")


type CachedSession = tuple[str, Ingress]


@pytest.fixture
async def cached_session(
    page: Page,
    browser_app: BrowserApp,
    store: SessionHTTP,
    event_logs: SessionHistory,
    history: History,
    environment: EnvironmentCluster,
    session_dispatcher: SessionDispatcherClient,
) -> AsyncIterator[CachedSession]:
    """Open one session and wait for it to be saved through its tail."""
    (session_id,), (source,) = await _seed_navigation_sessions(
        event_logs, history, store, session_dispatcher, environment, count=1
    )
    session = str(session_id)
    async with browser_app as (app, ingress):
        await app.login(page)
        await install_cache_probe(page)
        await page.goto(f"{ingress.url}/#/sessions/{session}")
        await page.get_by_text("Session 0 message 129", exact=True).wait_for(state="visible")
        await wait_until_cached(page, session, source.entries[-1].cursor)
        yield session, ingress


async def test_storage_settings_preserve_saved_session_totals_on_upgrade(browser_app: BrowserApp, page: Page) -> None:
    async with browser_app as (app, ingress):
        await app.login(page)
        url = f"{ingress.url}/seed-cache"
        await route_once(page, url, lambda route: route.fulfill(content_type="text/html", body="<html></html>"))
        await page.goto(url)
        await page.evaluate(
            """async () => {
                const bucket = await navigator.storageBuckets.open("agentplane-history");
                await new Promise((resolve, reject) => {
                    const request = bucket.indexedDB.open("agentplane-history-v2", 1);
                    request.onupgradeneeded = () => {
                        const db = request.result;
                        db.createObjectStore("entries", {keyPath: "id"});
                        db.createObjectStore("usage", {keyPath: "id"}).createIndex("eviction", "used");
                        db.createObjectStore("totals").put({threads: 2, bytes: 1536}, "history");
                    };
                    request.onerror = () => reject(request.error);
                    request.onsuccess = () => { request.result.close(); resolve(); };
                });
            }"""
        )
        await page.goto(f"{ingress.url}/#/environments")
        await page.get_by_role("button", name="Settings", exact=True).click()
        await page.get_by_role("tab", name="Storage", exact=True).click()
        storage = page.get_by_role("tabpanel", name="Storage", exact=True)
        await expect(storage.get_by_text("2 sessions", exact=True)).to_be_visible()
        await expect(storage.get_by_text("1.5 KiB of saved history", exact=True)).to_be_visible()


@pytest.mark.usefixtures("cached_session")
async def test_storage_settings_show_cached_session_usage(review_view: VisualPage) -> None:
    page = review_view.page
    await page.get_by_role("button", name="Settings", exact=True).click()
    await page.get_by_role("tab", name="Storage", exact=True).click()
    storage = page.get_by_role("tabpanel", name="Storage", exact=True)
    usage = storage.get_by_text("1 session", exact=True)
    await expect(usage).to_be_visible()
    await expect(storage.get_by_text("used (estimated)")).to_be_visible()

    # Chromium's origin-wide estimate fluctuates with unrelated writes. Give only the
    # visual refresh a fixed estimate and keep reading the actual Session cache.
    await page.evaluate("navigator.storage.estimate = async () => ({usage: 1.5 * 2 ** 20, quota: 4 * 2 ** 30})")
    try:
        await storage.get_by_role("button", name="Refresh").click()
        await expect(storage.get_by_text("1.5 MiB of 4 GiB used (estimated)", exact=True)).to_be_visible()
    finally:
        await page.evaluate("delete navigator.storage.estimate")
    await expect(usage).to_be_visible()
    await review_view.capture(name="settings-session-cache", target=page.get_by_role("dialog"))


async def test_reload_shows_the_saved_session_and_follows_on_from_it(page: Page, cached_session: CachedSession) -> None:
    session, ingress = cached_session
    saved = await page.evaluate("session => window.cacheProbe.saved(session)", session)
    await page.goto(f"{ingress.url}/auth/me")
    requests = recording_requests(page)
    release = asyncio.Event()

    async def hold_follow(route: Route) -> None:
        await release.wait()
        await route.continue_()

    await route_once(page, HISTORY + "FollowSession", hold_follow)
    try:
        await page.goto(f"{ingress.url}/#/sessions/{session}", wait_until="domcontentloaded")
        # The saved session shows while History has sent nothing of it.
        await expect(page.get_by_text("Session 0 message 129", exact=True)).to_be_visible()
        await expect(page.locator("[data-session-catchup]")).to_be_attached()
        (following,) = follows(requests)
        assert following.after_cursor == int(saved["through"])
        assert side_reads(requests) == []
    finally:
        release.set()
    await expect(page.locator("[data-session-catchup]")).to_have_count(0)


async def test_cross_tab_logout_clears_history_but_preserves_drafts(page: Page, cached_session: CachedSession) -> None:
    _, ingress = cached_session
    await page.reload(wait_until="domcontentloaded")
    await expect(page.get_by_text("Session 0 message 129", exact=True)).to_be_visible()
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


@pytest.mark.parametrize(
    ("viewport", "viewport_name"), [(DESKTOP, "desktop"), (MOBILE, "phone")], ids=["desktop", "phone"]
)
async def test_chronological_debug_is_lazy_paged_and_keeps_the_session(
    review_session_browser: SessionBrowser, review_view: VisualPage, viewport_name: str
) -> None:
    session_browser = review_session_browser
    page, source = session_browser.page, session_browser.source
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
    await session_browser.start_replay()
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


async def expect_archived_events(
    event_logs: SessionHistory, session_id: UUID, expected: list[event_log_pb2.EventEntry]
) -> list[event_log_pb2.EventEntry]:
    async with asyncio.timeout(15):
        while True:
            events = await event_logs.events(session_id, limit=100)
            if events == expected:
                return events
            await asyncio.sleep(0.01)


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


def _posted_input(request: Request) -> command_pb2.Command:
    assert request.post_data_buffer is not None
    body = session_dispatcher_pb2.SubmitInputRequest.FromString(request.post_data_buffer)
    assert body.session_id
    return command_pb2.Command(command_id=body.command_id, submit_input=command_pb2.SubmitInput(text=body.text))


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


async def click_evidence(scope: Locator) -> None:
    """Click the Evidence toggle under `scope` the way a reader reaches it: it shows while its item is hovered."""
    toggle = scope.locator(".transcript-inspection-toggle")
    await toggle.locator("xpath=ancestor::*[contains(@class, 'transcript-inspection-owner')][1]").hover()
    await toggle.click()


async def expand_item_evidence(page: Page) -> None:
    await click_evidence(page.locator('[data-session-anchor="3"]'))


async def open_debug_history(page: Page) -> None:
    """Debug history lives in the composer's overflow menu, not a standalone button."""
    await page.get_by_role("button", name="More", exact=True).click()
    await page.get_by_role("menuitem", name="Debug history", exact=True).click()


@pytest.mark.parametrize("replay_after", [4])
async def test_unobserved_committed_admission_reconciles_once_after_reload(session_browser: SessionBrowser) -> None:
    page, source = session_browser.page, session_browser.source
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
            assert (await session_browser.replay_held()).cursor >= 5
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
            assert (await session_browser.replay_held()).cursor >= 5
        await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
        await expect(pending.get_by_text(command.submit_input.text, exact=True)).to_be_visible()
        await expect(pending.locator('[data-stage="admitted"]')).to_be_visible()
        await expect(page.locator("[data-session-catchup]")).to_be_attached()
        assert source.runner.commands.empty(), "reload must not manufacture a second command"

        session_browser.release_replay()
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
    page, source = session_browser.page, session_browser.source
    await session_browser.start_replay()
    await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()
    for text in (" and preceding delta A", " and preceding delta B"):
        source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=text)))
    async with asyncio.timeout(15):
        assert (await session_browser.replay_held()).cursor >= 5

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

    session_browser.release_replay()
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
    page, source = session_browser.page, session_browser.source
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
                assert (await session_browser.replay_held()).cursor > latest.cursor
            assert dispatched_command_id(await response.body()) == command.command_id
            drop_reply.set()
            await expect(page.locator('[data-stage="unconfirmed"]')).to_be_visible()

        # Open a second tab while the first still waits for the admission in History.
        await second.goto(page.url)
        session_browser.release_replay()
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
    page, source = session_browser.page, session_browser.source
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
                assert (await session_browser.replay_held()).cursor >= 5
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
                session_browser.disconnect_replay()
                for text in (" and disconnected delta A", " and disconnected delta B"):
                    source.append(
                        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text=text))
                    )
            continuation = window_read(await reconnecting.value)
            assert isinstance(continuation, history_service_pb2.FollowSessionRequest)
            assert continuation.after_cursor == 4
            async with asyncio.timeout(15):
                assert (await session_browser.replay_held()).cursor >= 5
            assert await document.evaluate("original => original === document")
            await expect(pending.locator("[data-command-id]")).to_have_attribute("data-command-id", command.command_id)
            await expect(pending.locator('[data-stage="unconfirmed"]')).to_be_visible()
            await expect(page.get_by_text("Test retained prefix", exact=True)).to_be_visible()

            session_browser.release_replay()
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
