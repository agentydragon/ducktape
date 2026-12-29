"""Helpers shared by the real-browser Session suites."""

import asyncio
from collections.abc import Awaitable, Callable
from pathlib import Path
from typing import Any
from uuid import UUID

from playwright.async_api import Locator, Page, Request, Route
from python.runfiles import Runfiles

from agentplane.app.testing.history_requests import window_read
from agentplane.history_service.api import history_service_pb2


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


HISTORY = "**/upstream/history/agentplane.history_service.HistoryService/"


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


async def click_evidence(scope: Locator) -> None:
    """Click the Evidence toggle under `scope` the way a reader reaches it: it shows while its item is hovered."""
    toggle = scope.locator(".transcript-inspection-toggle")
    await toggle.locator("xpath=ancestor::*[contains(@class, 'transcript-inspection-owner')][1]").hover()
    await toggle.click()
