"""Fixtures and helpers shared by the real-browser Session tests in `agentplane/app/browser/`."""

import asyncio
import json
import time
from collections.abc import AsyncIterator, Callable, Iterator
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from dataclasses import dataclass
from functools import partial
from pathlib import Path
from uuid import UUID, uuid4

import httpx
import pytest
from playwright.async_api import Locator, Page, async_playwright, expect

from agentplane.app.testing import browser_timing, history_probe, session_view_marks
from agentplane.app.testing.browser_certificate import BrowserCertificate, browser_certificate
from agentplane.app.testing.browser_diagnostics import before_deadline, record_diagnostic_error, startup_diagnostics
from agentplane.app.testing.go_app import AppProcess
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.http2_proxy import BrowserFrontend, Ingress, http2_proxy
from agentplane.app.testing.replication_process import EnvironmentsAccess, GatewayAccess, app_process
from agentplane.app.testing.replication_source import (
    ENVIRONMENT,
    SESSION,
    SOURCE_EPOCH,
    Opened,
    ReplicationSource,
    add_replication_source,
)
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.controller_site import EnvironmentSite
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.controlplane.session_dispatcher.testing.runner_server import runner_server
from agentplane.frontend.sessions.testing.history_interactions import expect_projected_cursor, session_page_script
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.proto import event_log_pb2, event_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.frontend_visual.context import (
    deterministic_browser_context,
    disable_animations_script,
    frozen_clock_script,
)
from testing.frontend_visual.viewports import DESKTOP, Viewport

# gazelle:include_dep @pypi//protobuf


@pytest.fixture
def certificate(tmp_path: Path) -> Iterator[BrowserCertificate]:
    certificate = browser_certificate(tmp_path / "tls")
    try:
        yield certificate
    finally:
        certificate.port_reservation.close()


@pytest.fixture
def viewport() -> Viewport:
    return DESKTOP


@pytest.fixture
async def page(
    request: pytest.FixtureRequest, certificate: BrowserCertificate, monkeypatch: pytest.MonkeyPatch, viewport: Viewport
) -> AsyncIterator[Page]:
    # Route.fetch runs in Playwright's Node driver, outside Chromium's SPKI trust setting.
    monkeypatch.setenv("NODE_EXTRA_CA_CERTS", str(certificate.directory / "certificate.pem"))
    with browser_timing.sample_machine(undeclared_outputs_dir() / f"{request.node.name}-machine-timing.jsonl"):
        async with (
            async_playwright() as playwright,
            # Font-pinned profile and raster flags: the screenshots here are review assets, and unpinned
            # hinting, LCD text and Skia opts render differently from one executor to the next.
            deterministic_browser_context(
                playwright,
                viewport=viewport.size,
                frozen_now_ms=None,
                extra_args=[f"--ignore-certificate-errors-spki-list={certificate.spki}"],
            ) as context,
        ):
            await context.add_init_script(disable_animations_script())
            await context.add_init_script(path=browser_timing.script_path())
            capture_geometry = history_probe.enabled()
            await context.add_init_script(path=session_view_marks.script_path())
            if capture_geometry:
                await context.add_init_script(path=history_probe.script_path())
            await context.add_init_script(path=session_page_script())
            await context.tracing.start(screenshots=True, snapshots=True, sources=True)
            opened = await context.new_page()
            await history_probe.throttle_cpu(context, opened)
            errors: list[str] = []
            opened.on("pageerror", lambda error: errors.append(str(error)))
            try:
                yield opened
                assert not errors, errors
            finally:
                if capture_geometry:
                    await history_probe.write_results(
                        opened, undeclared_outputs_dir() / f"{request.node.name}-history-probe.json"
                    )
                await session_view_marks.write(
                    opened, undeclared_outputs_dir() / f"{request.node.name}-session-view-marks.jsonl"
                )
                await browser_timing.write(
                    opened, undeclared_outputs_dir() / f"{request.node.name}-browser-timing.jsonl"
                )
                await context.tracing.stop(path=undeclared_outputs_dir() / f"{request.node.name}-trace.zip")


@dataclass
class SessionBrowser:
    page: Page
    source: ReplicationSource
    store: SessionHTTP
    event_logs: SessionHistory
    content: SessionHistory
    history: History
    opened: Opened
    ingress: Ingress

    async def start_replay(self) -> None:
        """Release the history copy and wait until the browser applies its current projection."""
        self.opened.replay.set()
        await expect_projected_cursor(self.page, self.source.entries[-1].cursor)


@asynccontextmanager
async def scripted_runner(
    source: ReplicationSource,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    environment_control: EnvironmentControlClient,
    tmp_path: Path,
) -> AsyncIterator[None]:
    """`source`'s scripted Runtime, observed by Environments as `environment`'s Runtime."""
    async with runner_server(
        "127.0.0.1:9090",
        gateway_service.environment_service.issue_workload_tls(
            environment.environment_runtime_identity_uri, tmp_path / "environment-runtime-transport"
        ),
        partial(add_replication_source, source),
        boot_id=source.boot_id,
    ):
        await gateway_service.environment_service.wait_for_runner(environment_control, environment)
        yield


type BrowserApp = AbstractAsyncContextManager[tuple[AppProcess, Ingress]]


@pytest.fixture
def browser_app(
    browser_frontend: BrowserFrontend,
    db_url: str,
    history_service: GoHistoryService,
    environment: EnvironmentSite,
    gateway_access: GatewayAccess,
    gateway_service: DispatcherProcess,
    certificate: BrowserCertificate,
) -> BrowserApp:
    """Start the app and its HTTP/2 ingress when the test has prepared its Environment and runner."""

    @asynccontextmanager
    async def start() -> AsyncIterator[tuple[AppProcess, Ingress]]:
        async with (
            app_process(
                db_url,
                history_service,
                environments=EnvironmentsAccess(
                    kubeconfig=environment.server.kubeconfig, namespace=environment.namespace
                ),
                gateway=gateway_access,
                environment_service=gateway_service.environment_service,
                certificate=certificate,
            ) as app,
            http2_proxy(app.url, certificate, browser_frontend) as ingress,
        ):
            yield app, ingress

    return start()


@pytest.fixture
def session_source(environment: EnvironmentCluster) -> ReplicationSource:
    source = ReplicationSource(environment_uid=environment.uid)
    source.attached.active_turn_id = "test-browser-turn"
    source.append(event_pb2.Event(harness_started=event_pb2.HarnessStarted(pid=123)))
    source.append(
        event_pb2.Event(
            turn_started=event_pb2.TurnStarted(turn_id="test-browser-turn", model=source.attached.spec.model)
        )
    )
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="test-browser-item", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
        )
    )
    source.append(
        event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-browser-item", text="Test retained prefix"))
    )
    return source


async def create_browser_session(
    dispatcher: SessionDispatcherClient, session_id: UUID, source: ReplicationSource, environment: EnvironmentCluster
) -> None:
    """Submit the scripted source's spec. Only tests with a running peer wait for acceptance."""
    await dispatcher.unary(
        dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(
            session_id=str(session_id), spec=source.attached.spec, identity_uid=environment.execution_identity.uid
        ),
    )


@asynccontextmanager
async def _browser_store(app: AppProcess, ingress: Ingress) -> AsyncIterator[SessionHTTP]:
    """Use the browser's app for test RPCs. Only cross-replica tests need a second app."""
    assert app.login_ca is not None
    async with httpx.AsyncClient(
        base_url=ingress.url, verify=app.login_ca, headers={"Origin": ingress.url}, timeout=60
    ) as client:
        yield SessionHTTP(client)


@pytest.fixture
def open_session_browser(
    request: pytest.FixtureRequest,
    browser_app: BrowserApp,
    event_logs: SessionHistory,
    content: SessionHistory,
    session_source: ReplicationSource,
    history: History,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    environment_control: EnvironmentControlClient,
    session_dispatcher: SessionDispatcherClient,
    tmp_path: Path,
) -> Callable[[Page], AbstractAsyncContextManager[SessionBrowser]]:
    @asynccontextmanager
    async def open_browser(page: Page) -> AsyncIterator[SessionBrowser]:
        trace_path = undeclared_outputs_dir() / f"{request.node.name}-browser-open-{uuid4().hex}.jsonl"

        def record(phase: str, error: BaseException | None = None) -> None:
            with trace_path.open("a") as output:
                output.write(
                    json.dumps(
                        {"time_ns": time.time_ns(), "phase": phase, "error": type(error).__name__ if error else None}
                    )
                    + "\n"
                )

        session_id = await event_logs.seed(ENVIRONMENT, SESSION)
        async with (
            scripted_runner(session_source, environment, gateway_service, environment_control, tmp_path),
            session_source.ingesting(history),
            browser_app as (app, ingress),
            _browser_store(app, ingress) as store,
        ):
            await create_browser_session(session_dispatcher, session_id, session_source, environment)
            await accepted_session(session_dispatcher, session_id)
            # The operator session the app's relay of the Dispatcher's watch requires.
            record("login_start")
            await app.login(page)
            record("login_done")
            store.http.cookies.update(app.cookies)
            await store.rename(session_id, "Browser session")
            profile_session = None
            navigation_started_at = None
            navigation_done = False
            try:
                with startup_diagnostics(trace_path):
                    async with asyncio.timeout(30):
                        record("opened_wait_start")
                        opened = await session_source.opened.get()
                        record("opened_wait_done")
                        profile_session = await page.context.new_cdp_session(page)
                        record("profile_start")
                        await profile_session.send("Profiler.enable")
                        await profile_session.send("Profiler.start")
                        record("profile_ready")
                        navigation_started_at = time.monotonic()
                        record("navigation_start")
                        try:
                            await page.goto(f"{ingress.url}/#/sessions/{session_id}")
                        except BaseException as error:
                            record("navigation_failed", error)
                            raise
                        record("navigation_done")
                        navigation_done = True
            finally:
                if profile_session is not None:
                    slow = navigation_started_at is not None and (
                        not navigation_done or time.monotonic() - navigation_started_at >= 8
                    )
                    profile_path = trace_path.with_name(trace_path.stem + "-renderer.cpuprofile")
                    error_path = trace_path.with_name(trace_path.stem + "-renderer-profile-error.txt")
                    cleanup_deadline = time.monotonic() + 5
                    try:
                        # The startup verdict is already decided. Allow at most five more
                        # seconds to drain a renderer that unblocks just after the deadline.
                        record("profile_stop_start")
                        profile = await before_deadline(profile_session.send("Profiler.stop"), cleanup_deadline)
                        record("profile_stop_done")
                        if slow:
                            payload = json.dumps(profile["profile"]).encode()
                            if len(payload) > 5_000_000:
                                record_diagnostic_error(
                                    error_path, f"renderer CPU profile exceeded 5 MB: {len(payload)} bytes"
                                )
                            else:
                                profile_path.write_bytes(payload)
                    except Exception as error:
                        record_diagnostic_error(error_path, f"Profiler.stop: {type(error).__name__}: {error}")
                    finally:
                        try:
                            await before_deadline(profile_session.detach(), cleanup_deadline)
                            record("profile_detach_done")
                        except Exception as error:
                            record_diagnostic_error(error_path, f"CDP detach: {type(error).__name__}: {error}")
            yield SessionBrowser(page, session_source, store, event_logs, content, history, opened, ingress)

    return open_browser


@pytest.fixture
async def session_browser(
    page: Page, open_session_browser: Callable[[Page], AbstractAsyncContextManager[SessionBrowser]]
) -> AsyncIterator[SessionBrowser]:
    async with open_session_browser(page) as browser:
        yield browser


# Messages a seeded turn holds, so a long Session opens on its newest turns with older ones a page away.
TURN_MESSAGES = 10


def append_messages(
    session_browser: SessionBrowser, prefix: str, numbers: range, text: Callable[[int], str]
) -> event_log_pb2.EventEntry:
    """One finished assistant message per number, a turn to each ten; the entry of the last."""
    source = session_browser.source
    latest = None
    for number in numbers:
        if number % TURN_MESSAGES == 0:
            source.append(
                event_pb2.Event(
                    turn_completed=event_pb2.TurnCompleted(
                        turn_id=source.attached.active_turn_id, status=event_pb2.TURN_STATUS_COMPLETED
                    )
                )
            )
            source.attached.active_turn_id = f"{prefix}-turn-{number:03d}"
            source.append(
                event_pb2.Event(
                    turn_started=event_pb2.TurnStarted(
                        turn_id=source.attached.active_turn_id, model=source.attached.spec.model
                    )
                )
            )
        item_id = f"{prefix}-{number:03d}"
        source.append(
            event_pb2.Event(
                item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
            )
        )
        latest = source.append(
            event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id=item_id, text=text(number)))
        )
    assert latest is not None
    return latest


def append_items(session_browser: SessionBrowser, prefix: str, numbers: range) -> event_log_pb2.EventEntry:
    """Messages of varying height, as `append_messages` appends them."""
    return append_messages(
        session_browser,
        prefix,
        numbers,
        lambda number: f"Window message {number:03d}: " + "measured variable-height text " * (number % 4 + 1),
    )


async def freeze_page_clock(page: Page) -> None:
    """From the next navigation, read the clock ten minutes after `ReplicationSource`'s first event.

    For a capture: the source's ages then read the same whatever day the test runs, and no stream looks
    disconnected for long enough to show the top bar's spinner. The Authored Threads stream never
    connects here, so with a live clock the spinner depends on how long the page has been open.
    """
    await page.add_init_script(frozen_clock_script((SOURCE_EPOCH + 600) * 1000))


async def show_fixed_environment_id(page: Page, environment: EnvironmentCluster) -> None:
    """Rewrite the short ID that the sidebar and the title bar show for a deleted `environment`.

    For a capture: the UID is random in every run, and a deleted Environment has no name to show instead.
    """
    short_id = environment.uid[:8]
    await expect(page.get_by_text(short_id).filter(visible=True)).to_have_count(2)
    await page.evaluate(
        """shortId => {
            const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
            while (texts.nextNode()) texts.currentNode.data = texts.currentNode.data.replace(shortId, "00000000");
        }""",
        short_id,
    )


def message_composer(page: Page) -> Locator:
    return page.get_by_role("textbox", name="Message", exact=True)
