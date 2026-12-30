"""Render the decision-first Spend page with synthetic allowance data.

Screenshot artifacts are published for PR review; this does not exercise private
login or assert that a deployed authenticated browser looks the same.
"""

from __future__ import annotations

import asyncio

import pytest
import pytest_bazel
from playwright.async_api import Page, Route, expect

from testing.frontend_visual.capture import VisualPage

# pytest_plugins loads these by name; Gazelle cannot see the dependencies.
# gazelle:include_dep //util:playwright
# gazelle:include_dep //dashboard/frontend/spend/testing:spend_page
pytest_plugins = ("util.playwright", "dashboard.frontend.spend.testing.spend_page")


async def test_overview_loads_both_streams_and_links_to_each_dashboard(
    page: Page, view: VisualPage, dashboard_url: str
) -> None:
    event_requests: list[str] = []
    page.on(
        "request",
        lambda request: (
            event_requests.append(request.url) if "/api/" in request.url and "/events" in request.url else None
        ),
    )
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await expect(page.get_by_role("heading", name="Overview")).to_be_visible()
    await expect(page.get_by_text("Quota source healthy", exact=True)).to_be_visible()
    await expect(page.get_by_text("Spend source healthy", exact=True)).to_be_visible()
    await expect(page.get_by_role("heading", name="Codex")).to_be_visible()
    await expect(page.get_by_text("Available allowance", exact=True)).to_be_visible()
    await expect(page.get_by_text("Allowance needs review. These figures are provisional.")).to_be_visible()
    await view.capture("dashboard-overview")
    await page.get_by_role("link", name="Open AI quota").click()
    await expect(page.get_by_role("heading", name="AI quota")).to_be_visible()
    await expect(page).to_have_url(f"{dashboard_url}/aiquota")
    await page.get_by_role("navigation", name="Dashboard").get_by_role("link", name="Overview").click()
    await expect(page.get_by_role("heading", name="Overview")).to_be_visible()
    await page.get_by_role("navigation", name="Dashboard").get_by_role("link", name="Spending").click()
    await expect(page.get_by_role("navigation", name="Spending navigation")).to_be_visible()
    await page.get_by_role("tab", name="Transactions").click()
    await expect(page).to_have_url(f"{dashboard_url}/spending/transactions")
    await page.go_back()
    await expect(page).to_have_url(f"{dashboard_url}/spending")
    await page.go_back()
    await expect(page).to_have_url(f"{dashboard_url}/")
    await page.go_forward()
    await expect(page).to_have_url(f"{dashboard_url}/spending")
    await expect(page.get_by_role("navigation", name="Spending navigation")).to_be_visible()
    purchase = page.get_by_label("Hypothetical flexible purchase")
    await purchase.fill("125")
    await page.get_by_role("link", name="Dashboard").click()
    await expect(page.get_by_role("heading", name="Overview")).to_be_visible()
    await page.get_by_role("navigation", name="Dashboard").get_by_role("link", name="Spending").click()
    await expect(purchase).to_have_value("$125")
    assert sum("/api/quota/v1/events" in url for url in event_requests) == 1
    assert sum("/api/spend/v2/events" in url for url in event_requests) == 1


async def test_offline_overview_retains_reading_and_generation_times(
    page: Page, view: VisualPage, dashboard_url: str
) -> None:
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    spend = page.get_by_role("region", name="Spending")
    quota = page.get_by_role("region", name="AI quota")
    await expect(spend.get_by_text("Spend source healthy")).to_be_visible()
    await expect(quota.get_by_text("Quota source healthy")).to_be_visible()
    observed, generated = await page.evaluate(
        "['2026-10-15T11:00:00Z', '2026-10-15T12:00:00Z'].map(t => new Date(t).toLocaleString())"
    )
    await page.evaluate("window.dispatchEvent(new Event('offline'))")
    for card in (spend, quota):
        await expect(card.get_by_text("Browser offline · latest received view retained")).to_be_visible()
        await expect(card.get_by_text("Oldest reading")).to_be_visible()
    await expect(quota.get_by_text("Quotas fetched")).to_have_count(0)
    await expect(spend.get_by_text(f"Oldest reading {observed}", exact=True)).to_be_visible()
    await expect(spend.get_by_text(f"View generated {generated}", exact=True)).to_be_visible()
    await view.capture("dashboard-overview-offline")
    await page.evaluate("window.dispatchEvent(new Event('online'))")
    await expect(spend.get_by_text("Spend source healthy")).to_be_visible()
    await expect(quota.get_by_text("Quota source healthy")).to_be_visible()


async def test_overview_mobile_dark_theme(page: Page, view: VisualPage, dashboard_url: str) -> None:
    await page.set_viewport_size({"width": 390, "height": 844})
    await page.emulate_media(color_scheme="dark")
    await page.goto(dashboard_url, wait_until="domcontentloaded")
    await expect(page.get_by_text("Quota source healthy", exact=True)).to_be_visible()
    await expect(page.get_by_text("Spend source healthy", exact=True)).to_be_visible()
    await expect(page.locator("html")).to_have_attribute("data-mantine-color-scheme", "dark")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    view.errors.assert_none(context="Mobile dashboard overview")
    await view.capture("dashboard-overview-mobile-dark", label="390px dark overview", full_page=True)


async def test_expired_session_after_closed_stream_restores_spending_deep_link(page: Page, dashboard_url: str) -> None:
    session_checks = 0
    login_finished = asyncio.Event()

    async def serve_session(route: Route) -> None:
        nonlocal session_checks
        session_checks += 1
        await route.fulfill(status=401 if session_checks == 2 else 200)

    async def close_stream(route: Route) -> None:
        await route.fulfill(status=204)

    async def finish_login(route: Route) -> None:
        await route.fulfill(status=302, headers={"location": "/"})
        login_finished.set()

    await page.route("**/api/session", serve_session)
    await page.route("**/api/quota/v1/events", close_stream)
    await page.route("**/api/spend/v2/events*", close_stream)
    await page.route("**/auth/login", finish_login)
    await page.goto(f"{dashboard_url}/spending/transactions?period=rolling_7d", wait_until="domcontentloaded")
    await asyncio.wait_for(login_finished.wait(), timeout=12)
    await expect(page).to_have_url(f"{dashboard_url}/spending/transactions?period=rolling_7d", timeout=12_000)
    await expect(page.get_by_role("tab", name="Transactions")).to_have_attribute("aria-selected", "true")
    assert session_checks >= 3


@pytest.mark.asyncio
async def test_spending_fragment_does_not_change_the_route(page: Page, dashboard_url: str) -> None:
    async def close_stream(route: Route) -> None:
        await route.fulfill(status=204)

    await page.route("**/api/session", close_stream)
    await page.route("**/api/quota/v1/events", close_stream)
    await page.route("**/api/spend/v2/events*", close_stream)
    await page.goto(f"{dashboard_url}/spending#/transactions", wait_until="domcontentloaded")
    await expect(page).to_have_url(f"{dashboard_url}/spending#/transactions")
    await expect(page.get_by_role("tab", name="Spending")).to_have_attribute("aria-selected", "true")
    await expect(page.get_by_role("tab", name="Transactions")).to_have_attribute("aria-selected", "false")


@pytest.mark.parametrize(
    ("width", "inline_navigation"), [(320, False), (390, False), (1024, False), (1200, True), (1280, True)]
)
async def test_header_navigation_and_sign_out(
    page: Page, dashboard_url: str, width: int, inline_navigation: bool
) -> None:
    await page.set_viewport_size({"width": width, "height": 844})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    menu_button = page.get_by_role("button", name="Open page navigation")
    tabs = page.get_by_role("tablist", name="Spend pages")
    direct_sign_out = page.get_by_role("button", name="Sign out")
    if inline_navigation:
        await expect(menu_button).to_be_hidden()
        await expect(tabs).to_be_visible()
    else:
        await expect(tabs).to_be_hidden()
        await expect(menu_button).to_be_visible()
    await expect(
        page.get_by_role("navigation", name="Dashboard").get_by_role("link", name="Spending")
    ).to_have_attribute("aria-current", "page")
    badge = page.get_by_role("navigation", name="Spending navigation").get_by_text("Spend source healthy", exact=True)
    await expect(badge).to_be_visible()
    await expect(direct_sign_out).to_be_visible()
    assert await direct_sign_out.locator("xpath=ancestor::form").get_attribute("action") == "/auth/logout"
    assert await direct_sign_out.locator("xpath=ancestor::form").get_attribute("method") == "post"
    if not inline_navigation:
        await menu_button.click()
        await expect(page.get_by_role("menuitem", name="Net Worth")).to_be_visible()
    if width == 1024:
        await page.set_viewport_size({"width": 1200, "height": 844})
        await expect(menu_button).to_be_hidden()
        await expect(tabs).to_be_visible()


async def test_history_refresh_on_initial_event_without_view_get(page: Page, dashboard_url: str) -> None:
    release_events = asyncio.Event()
    events_requested = asyncio.Event()
    view_requests: list[str] = []

    async def delayed_events(route: Route) -> None:
        events_requested.set()
        await release_events.wait()
        await route.continue_()

    async def reject_view(route: Route) -> None:
        view_requests.append(route.request.url)
        await route.abort()

    await page.route("**/api/spend/v2/view*", reject_view)
    await page.route("**/api/spend/v2/events*", delayed_events)
    try:
        await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
        await events_requested.wait()
        assert view_requests == []
        async with page.expect_request("**/api/spend/v1/spending-history?history_days=30"):
            release_events.set()
        await page.locator("canvas[aria-label]").wait_for()
        assert view_requests == []
    finally:
        release_events.set()


if __name__ == "__main__":
    pytest_bazel.main()
