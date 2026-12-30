"""Real-browser coverage of Session behavior through the built SPA and app service."""

from collections.abc import AsyncIterator

import pytest
import pytest_bazel
from playwright.async_api import Page, expect

from agentplane.app.browser.session_browser_helpers import (
    install_cache_probe,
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
