"""Real-browser coverage of Session behavior through the built SPA and app service."""

import asyncio
from collections.abc import AsyncIterator

import pytest
import pytest_bazel
from playwright.async_api import Page, Route, expect

from agentplane.app.browser.session_browser_helpers import (
    HISTORY,
    follows,
    install_cache_probe,
    recording_requests,
    route_once,
    side_reads,
    wait_for_async_function,
    wait_until_cached,
)
from agentplane.app.browser.session_browser_navigation_helpers import CachedSession, _seed_navigation_sessions
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.session_browser import BrowserApp
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.history_service.testing.history import History
from testing.frontend_visual.capture import VisualPage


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
        await expect(storage.get_by_text("1.5 MiB of 4.0 GiB used (estimated)", exact=True)).to_be_visible()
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


if __name__ == "__main__":
    pytest_bazel.main()
