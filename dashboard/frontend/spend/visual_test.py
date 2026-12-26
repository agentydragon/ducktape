"""Render the decision-first Spend page with synthetic allowance data.

Screenshot artifacts are published for PR review; this does not exercise private
login or assert that a deployed authenticated browser looks the same.
"""

from __future__ import annotations

import asyncio
from datetime import date, timedelta

import pytest
import pytest_bazel
from playwright.async_api import Page, Route, expect
from python.runfiles import Runfiles

from dashboard.frontend.spend.testing.spend_page import (
    expand_accordion,
    expect_tooltip_hidden,
    expect_tooltip_rendered,
    select_spend_page,
)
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


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_net_worth_navigation_and_history(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    async def serve_balances(route: Route) -> None:
        assets_and_debts = [(172000, 15000)] * 29 + [
            (175000, 18000),
            (173000, 15000),
            None,
            (189000, 12500),
            (192000, 12000),
        ]
        account_changes = (
            [None] + [(0, 0, 0)] * 28 + [(3500, -500, -3000), (-1500, -500, 3000), None, None, (3500, -500, 500)]
        )
        starting_day = date(2026, 9, 10)
        await route.fulfill(
            json={
                "account_labels": ["Example Brokerage", "Example Bank", "Example Credit Card"],
                "days": [
                    {
                        "date": day.isoformat(),
                        "account_changes_minor_units": [change * 100 for change in changes] if changes else None,
                        "totals": (
                            None
                            if balances is None
                            else {
                                "assets_minor_units": balances[0] * 100,
                                "debt_minor_units": balances[1] * 100,
                                "net_minor_units": (balances[0] - balances[1]) * 100,
                                "observed_from": f"{day}T01:10:00Z",
                                "observed_through": f"{day}T01:25:00Z",
                            }
                        ),
                    }
                    for day, balances, changes in (
                        (starting_day + timedelta(days=index), balances, changes)
                        for index, (balances, changes) in enumerate(zip(assets_and_debts, account_changes, strict=True))
                    )
                ],
            }
        )

    # Compare the actual x coordinates of the date labels Chart.js paints.
    await page.add_init_script(
        """(() => {
            const ticks = new WeakMap();
            window.readDateTicks = (canvas) => [...(ticks.get(canvas) ?? [])];
            const context = CanvasRenderingContext2D.prototype;
            const { clearRect, fillText } = context;
            context.clearRect = function (...args) {
                ticks.delete(this.canvas);
                return clearRect.apply(this, args);
            };
            context.fillText = function (text, x, y, ...args) {
                if (/^(Sep|Oct) [0-9]{1,2}(, 2026)?$/.test(text)) {
                    const labels = ticks.get(this.canvas) ?? new Map();
                    const point = this.getTransform().transformPoint(new DOMPoint(x, y));
                    labels.set(text, this.canvas.getBoundingClientRect().left + point.x / devicePixelRatio);
                    ticks.set(this.canvas, labels);
                }
                return fillText.call(this, text, x, y, ...args);
            };
        })()"""
    )

    await page.set_viewport_size({"width": width, "height": height})
    await page.route("**/api/spend/v1/net-worth", serve_balances)
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Net Worth")
    await expect(page).to_have_url(f"{dashboard_url}/spending/net-worth")
    if width == 1280:
        spending = await page.get_by_role("tab", name="Spending", exact=True).bounding_box()
        net_worth = await page.get_by_role("tab", name="Net Worth", exact=True).bounding_box()
        assert spending is not None
        assert net_worth is not None
        assert net_worth["y"] == spending["y"]
    await expect(page.get_by_text("Plaid-linked USD accounts only", exact=False)).to_be_visible()
    await expect(page.get_by_text("$180,000", exact=True)).to_be_visible()
    await expect(page.get_by_text("Gaps mark days", exact=False)).to_be_visible()
    chart = page.get_by_role("img", name="Net worth over time in US dollars")
    await expect(chart).to_be_visible()
    account_chart = page.get_by_role("img", name="Daily changes in net worth by account in US dollars")
    await expect(account_chart).to_be_visible()
    account_section = page.get_by_role("region", name="Daily change by account")

    async def expect_aligned_axes(first_date: str) -> None:
        await page.wait_for_function(
            """firstDate => {
                const canvases = [...document.querySelectorAll("canvas")];
                return canvases.length === 2 && canvases.every(
                    canvas => window.readDateTicks(canvas)[0]?.[0].split(",")[0] === firstDate
                );
            }""",
            arg=first_date,
        )
        net_ticks = await chart.evaluate("canvas => window.readDateTicks(canvas)")
        account_ticks = await account_chart.evaluate("canvas => window.readDateTicks(canvas)")
        assert [label for label, _ in account_ticks] == [label for label, _ in net_ticks]
        assert [x for _, x in account_ticks] == pytest.approx([x for _, x in net_ticks], abs=0.5)

    await expect(page.get_by_role("radio", name="30 days")).to_be_checked()
    await expect_aligned_axes("Sep 14")
    account_button = account_section.get_by_role("button", name="Example Brokerage")
    await expect(account_button).to_have_attribute("aria-pressed", "false")
    await account_button.click()
    await expect(account_button).to_have_attribute("aria-pressed", "true")
    await expect(account_chart).to_have_attribute("data-highlighted-accounts", "0")
    await account_button.click()
    await page.mouse.move(0, 0)
    await account_button.blur()
    await expect(account_button).to_have_attribute("aria-pressed", "false")
    await expect(account_chart).to_have_attribute("data-highlighted-accounts", "")
    await view.capture(f"linked-net-worth-{width}")
    await view.capture(f"linked-net-worth-account-changes-{width}", target=account_section)
    await page.get_by_text("All history", exact=True).click()
    await expect(page.get_by_role("radio", name="All history")).to_be_checked()
    await expect_aligned_axes("Sep 10")
    view.errors.assert_none(context="Linked net worth")


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_spending_decision_render(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await page.set_viewport_size({"width": width, "height": height})

    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await page.locator("canvas[aria-label]").wait_for()
    await page.get_by_text("$200", exact=True).wait_for()
    await expect(page.get_by_role("heading", name="Spending", level=1)).to_have_count(1)
    await expect(
        page.get_by_role("navigation", name="Spending navigation").get_by_text("Spend source healthy", exact=True)
    ).to_be_visible()
    await expect(page.get_by_text("Bars include recorded positive flexible purchases", exact=False)).to_be_hidden()
    await page.get_by_text("How this chart works", exact=True).click()
    await expect(page.get_by_text("Bars include recorded positive flexible purchases", exact=False)).to_be_visible()
    await page.get_by_text("How this chart works", exact=True).click()
    assert await page.evaluate(
        """() => {
            const chart = document.getElementById("spending-history-title");
            const allowance = document.getElementById("allowance-title");
            return Boolean(
                chart && allowance &&
                (chart.compareDocumentPosition(allowance) & Node.DOCUMENT_POSITION_FOLLOWING)
            );
        }"""
    )
    await expect(page.get_by_role("alert").get_by_text("1 charge ($15) need review")).to_have_count(1)
    await expect(page.get_by_role("heading", name="Can I afford this?")).to_have_count(1)
    pair_review = page.get_by_role("alert").filter(has_text="Allowance needs review")
    await expect(pair_review.get_by_text("example-reversal-needs-review", exact=False)).to_be_visible()
    await expect(
        pair_review.get_by_text("Original selector matched 0 retained transactions", exact=False)
    ).to_be_visible()
    await expect(page.get_by_label("History days").get_by_text("7 days", exact=True)).to_have_count(1)
    await expect(page.locator('span[title="$12.50"]').first).to_be_attached()
    await expect(page.locator('span[title="$200.00"]').first).to_be_attached()
    await expect(page.get_by_label("History days").get_by_text("30 days", exact=True)).to_have_count(1)
    await expect(page.get_by_text("$13 / day", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Provisional leash ~$23 / day.", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Pace ≤ provisional leash", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Oldest linked sync", exact=False)).to_have_count(1)
    await expect(page.get_by_text("Unmatched in selected window: 1 ($15)", exact=False)).to_have_count(1)
    await expect(page.get_by_text("$75", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Provisional card total since", exact=False)).to_have_count(1)
    await expect(page.get_by_text("Includes purchases outside the allowance", exact=False)).to_have_count(1)
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await expect(page.get_by_text("Oldest reading", exact=False)).to_contain_text("View generated")
    # The chart interactions can leave the sticky header halfway down a full-page capture.
    await page.evaluate("window.scrollTo(0, 0)")
    normal = f"dashboard-{width}.png"
    await view.capture(normal.removesuffix(".png"), label=f"{width}px available", full_page=True, animations="disabled")
    sync_help = page.get_by_role("button", name="About Linked sync time")
    await sync_help.click()
    await expect(page.get_by_text("The oldest successful sync of a Plaid Item", exact=False)).to_be_visible()
    await sync_help.click()
    await page.get_by_label("History days").get_by_text("90 days", exact=True).click()
    await expect(page.locator("#spending-history-summary")).to_contain_text("over 90 days")
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    thirty_days = f"dashboard-{width}-30-days.png"
    await view.capture(
        thirty_days.removesuffix(".png"),
        label=f"{width}px 30-day category chart",
        full_page=True,
        animations="disabled",
    )
    await page.get_by_label("History days").get_by_text("7 days", exact=True).click()
    await expect(page.locator("#spending-history-summary")).to_contain_text("over 7 days")
    await page.get_by_label("Hypothetical flexible purchase").fill("250")
    await page.get_by_text("Over allowance", exact=True).last.wait_for()
    await expect(page.get_by_text("-$50", exact=True)).to_have_count(1)
    await expect(page.get_by_text("$175 short before", exact=False)).to_have_count(1)
    view.errors.assert_none(context="Spend")
    await page.get_by_label("Hypothetical flexible purchase").fill("200.01")
    await expect(page.get_by_text("-$0.01", exact=True)).to_have_count(1)
    await expect(page.locator('span[title="-$0.01"]')).to_have_count(1)
    exceeded = f"dashboard-{width}-purchase.png"
    await view.capture(
        exceeded.removesuffix(".png"), label=f"{width}px hypothetical purchase", full_page=True, animations="disabled"
    )


async def test_history_controls_and_category_highlighting(page: Page, view: VisualPage, dashboard_url: str) -> None:
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    graph = page.get_by_role("region", name="Spending over time")
    await graph.locator("canvas").wait_for()
    await expect(graph.get_by_label("7-day moving average")).to_be_checked()
    await expect(graph.get_by_label("30-day moving average")).to_be_checked()
    bars = graph.get_by_label("Daily bars")
    await expect(bars).to_be_checked()
    with_bars = await graph.locator("canvas").screenshot(animations="disabled")
    await bars.uncheck()
    await expect(bars).not_to_be_checked()
    await page.evaluate("() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))")
    without_bars = await graph.locator("canvas").screenshot(animations="disabled")
    assert without_bars != with_bars
    await expect(graph.get_by_label("7-day moving average")).to_be_checked()
    await expect(graph.get_by_label("30-day moving average")).to_be_checked()
    await view.capture("spending-history-lines-only", label="Moving averages without daily bars", animations="disabled")
    await bars.check()
    await graph.get_by_label("7-day moving average").uncheck()
    await expect(graph.get_by_label("7-day moving average")).not_to_be_checked()
    await graph.get_by_label("History days").get_by_text("365 days", exact=True).click()
    await expect(graph.locator("#spending-history-summary")).to_contain_text("over 365 days")
    await expect(graph.get_by_label("30-day moving average")).to_be_checked()
    category = graph.get_by_role("button", name="Unclassified", exact=False).first
    await category.hover()
    await expect(graph.locator("canvas")).to_have_attribute("data-highlighted-categories", "unclassified")
    await category.click()
    await expect(category).to_have_attribute("aria-pressed", "true")
    await graph.get_by_text("How this chart works").hover()
    await expect(graph.locator("canvas")).to_have_attribute("data-highlighted-categories", "unclassified")
    other = graph.get_by_role("button", name="Holiday travel", exact=False)
    await other.click()
    await expect(other).to_have_attribute("aria-pressed", "true")
    await expect(category).to_have_attribute("aria-pressed", "true")
    await graph.get_by_text("How this chart works").hover()
    await expect(graph.locator("canvas")).to_have_attribute("data-highlighted-categories", "travel,unclassified")
    await view.capture(
        "spending-history-multiple-categories", label="Multiple highlighted categories", animations="disabled"
    )
    await category.click()
    await expect(category).to_have_attribute("aria-pressed", "false")
    await expect(other).to_have_attribute("aria-pressed", "true")
    await other.click()
    await graph.get_by_text("How this chart works").hover()
    await expect(graph.locator("canvas")).to_have_attribute("data-highlighted-categories", "")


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


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_spending_decision_dark_theme(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await page.emulate_media(color_scheme="dark")
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await page.get_by_role("heading", name="Where you stand").wait_for()
    await expect(page.locator("html")).to_have_attribute("data-mantine-color-scheme", "dark")
    view.errors.assert_none(context="Spend")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    initial = f"dashboard-dark-{width}.png"
    await view.capture(
        initial.removesuffix(".png"), label=f"{width}px dark theme", full_page=True, animations="disabled"
    )
    purchase_check = page.get_by_role("region", name="Can I afford this?")
    await purchase_check.get_by_label("Hypothetical flexible purchase").fill("100")
    await expect(purchase_check.get_by_text("Forecast or pace warning", exact=True)).to_be_visible()
    view.errors.assert_none(context="Spend")
    warning = f"dashboard-dark-{width}-warning.png"
    await view.capture(
        warning.removesuffix(".png"), label=f"{width}px dark pace warning", target=purchase_check, animations="disabled"
    )
    await purchase_check.get_by_label("Hypothetical flexible purchase").fill("250")
    await expect(purchase_check.get_by_text("Over allowance", exact=True)).to_be_visible()
    view.errors.assert_none(context="Spend")
    exceeded = f"dashboard-dark-{width}-exceeded.png"
    await view.capture(
        exceeded.removesuffix(".png"),
        label=f"{width}px dark over allowance",
        target=purchase_check,
        animations="disabled",
    )


async def test_partial_spending_shows_recent_reports_and_account_warning(
    page: Page, view: VisualPage, dashboard_url: str
) -> None:
    async def serve_partial(route: Route) -> None:
        await route.continue_(url=f"{dashboard_url}/api/spend/v2/events?partial=true")

    async def serve_partial_history(route: Route) -> None:
        await route.continue_(url=f"{route.request.url}&partial=true")

    await page.route("**/api/spend/v2/events*", serve_partial)
    await page.route("**/api/spend/v1/spending-history?*", serve_partial_history)
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await expect(page.get_by_text("Recorded flexible spending · partial coverage")).to_be_visible()
    await expect(page.get_by_text("Example Checking is missing from the latest Plaid account list.")).to_be_visible()
    await expect(page.get_by_text("Last 7 days", exact=True)).to_be_visible()
    await expect(page.get_by_text("Last 30 days", exact=True)).to_be_visible()
    await expect(page.get_by_label("Hypothetical flexible purchase")).to_have_count(0)
    await expect(page.get_by_text("Card statements", exact=True)).to_be_visible()
    await expect(page.get_by_text("Incomplete history", exact=True)).to_be_visible()
    await expect(page.locator("canvas[data-incomplete-days]")).to_have_attribute("data-incomplete-days", "5")
    await view.capture(
        "dashboard-partial-spending", label="Recorded spending with one account detached", full_page=True
    )


async def test_new_allowance_has_no_fake_zero_pace(page: Page, view: VisualPage, dashboard_url: str) -> None:
    async def serve_warmup(route: Route) -> None:
        await route.continue_(url=f"{dashboard_url}/api/spend/v2/events?warmup=true")

    await page.route("**/api/spend/v2/events*", serve_warmup)
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await page.get_by_text("Not enough data", exact=True).wait_for()
    await expect(page.get_by_text("Pace warming up", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Warming up", exact=True)).to_have_count(1)
    await expect(page.get_by_text("$700", exact=True).first).to_be_attached()
    await page.get_by_label("Hypothetical flexible purchase").fill("10")
    await expect(page.get_by_text("$690", exact=True)).to_have_count(1)
    await expect(page.get_by_text("Pace estimate warming up", exact=False)).to_have_count(1)
    image = "dashboard-warmup.png"
    await view.capture(
        image.removesuffix(".png"), label="New allowance warming up", full_page=True, animations="disabled"
    )


async def test_purchase_check_distinguishes_exhausted_and_over_allowance(page: Page, dashboard_url: str) -> None:
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await page.get_by_text("$200", exact=True).wait_for()

    await page.get_by_label("Hypothetical flexible purchase").fill("200")
    await expect(page.get_by_text("Allowance exhausted", exact=True)).to_have_count(1)

    await page.get_by_label("Hypothetical flexible purchase").fill("200.01")
    await expect(page.get_by_text("Over allowance", exact=True)).to_have_count(1)


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_review_rule_configuration_render(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Configuration")
    rule_notes = page.locator("details").filter(
        has_text="Unverified credit; inspect the earlier purchase before netting it."
    )
    await expect(rule_notes.locator("summary")).to_be_visible()
    await rule_notes.locator("summary").click()
    await page.get_by_text("Unverified credit; inspect the earlier purchase before netting it.").wait_for()
    await expect(page.get_by_text("Review", exact=True)).to_have_count(2)
    await expect(page.get_by_text('amount < 0 && (starts_with(name, "EXAMPLE") ||', exact=False)).to_have_count(1)
    await expect(page.get_by_text("One-off", exact=True)).to_have_count(2)
    one_off_id = page.get_by_text("example-funding-transfer", exact=True)
    await one_off_id.wait_for()
    # Long selectors need a readable column even when the badges wrap on mobile.
    one_off_box = await one_off_id.bounding_box()
    assert one_off_box is not None
    assert one_off_box["width"] >= 160
    await expect(
        page.get_by_text("Own-account funding leg, confirmed by the owner 2026-10-04.", exact=True)
    ).to_have_count(1)
    await expect(page.get_by_text('date == "2026-10-03"', exact=False)).to_have_count(1)
    await page.get_by_text("Full reversal pairs", exact=True).wait_for()
    await page.get_by_text("example-full-reversal", exact=True).wait_for()
    await page.get_by_text("example-reversal-needs-review", exact=True).wait_for()
    await expect(page.get_by_text("Original debit", exact=True)).to_have_count(2)
    await expect(page.get_by_text("Reversal credit", exact=True)).to_have_count(2)
    view.errors.assert_none(context="Spend")
    image = f"configuration-review-{width}.png"
    await view.capture(
        image.removesuffix(".png"), label=f"{width}px review rule", full_page=True, animations="disabled"
    )


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_contextual_help_keyboard_and_hover(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    help_button = page.get_by_role("button", name="About Estimate window", exact=True)
    await expect(help_button).to_be_visible()
    tooltip = page.get_by_role("tooltip")
    await expect(tooltip).to_be_hidden()
    await help_button.focus()
    await expect_tooltip_rendered(tooltip)
    await expect(tooltip).to_contain_text("recorded spending pace and balance forecast")
    await view.capture(f"spending-help-{width}", label=f"{width}px keyboard help", animations="disabled")
    await page.keyboard.press("Escape")
    await expect_tooltip_hidden(tooltip)
    await page.keyboard.press("Tab")
    await help_button.hover()
    await expect_tooltip_rendered(tooltip)
    await page.mouse.move(0, 0)
    await expect_tooltip_hidden(tooltip)
    view.errors.assert_none(context="Spend help")


async def test_contextual_help_touch(touch_page: Page, dashboard_url: str) -> None:
    await touch_page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    help_button = touch_page.get_by_role("button", name="About Estimate window", exact=True)
    tooltip = touch_page.get_by_role("tooltip")
    await help_button.tap()
    await expect_tooltip_rendered(tooltip)
    await help_button.tap()
    await expect_tooltip_hidden(tooltip)
    await help_button.tap()
    await expect_tooltip_rendered(tooltip)
    await touch_page.get_by_role("heading", name="Spending over time", exact=True).tap()
    await expect_tooltip_hidden(tooltip)


async def test_accordion_readiness_ignores_unrelated_animations(page: Page, runfiles: Runfiles) -> None:
    await page.set_content(
        (runfiles.root() / "ducktape/dashboard/frontend/spend/accordion-readiness-fixture.html").read_text()
    )
    await expand_accordion(page.get_by_role("button", name="Expand"))
    await expect(page.locator("#panel")).to_have_css("height", "120px")
    assert await page.locator("#spinner").evaluate("element => element.getAnimations().length") == 1


if __name__ == "__main__":
    pytest_bazel.main()
