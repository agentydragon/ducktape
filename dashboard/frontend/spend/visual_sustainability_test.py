"""Render the experimental Sustainability view with synthetic data."""

from __future__ import annotations

import asyncio
from collections.abc import Iterator
from typing import Literal

import pytest
import pytest_bazel
from fastapi.staticfiles import StaticFiles
from playwright.async_api import Page, Route, expect
from python.runfiles import Runfiles

from dashboard.frontend.spend.testing import sustainability
from dashboard.frontend.spend.testing.spend_page import (
    WINDOWS_ROUTE,
    expect_tooltip_hidden,
    expect_tooltip_rendered,
    select_spend_page,
    serve_windows,
)
from finance.plaid.spend.reconciliation import ReportStatus
from testing.asgi import serve_app_sync
from testing.frontend_visual.capture import VisualPage

# pytest_plugins loads these by name; Gazelle cannot see the dependencies.
# gazelle:include_dep //util:playwright
# gazelle:include_dep //dashboard/frontend/spend/testing:spend_page
pytest_plugins = ("util.playwright", "dashboard.frontend.spend.testing.spend_page")


async def fit_viewport_to_page(page: Page, width: int) -> None:
    """Grow the viewport to the page before opening a hover tooltip.

    A capture taller than the viewport resizes it, which can move the chart from under the pointer.
    """
    await page.set_viewport_size(
        {"width": width, "height": await page.evaluate("document.documentElement.scrollHeight")}
    )


@pytest.fixture(scope="module")
def component_url(runfiles: Runfiles) -> Iterator[str]:
    directory = runfiles.root() / "ducktape/dashboard/frontend/spend/harness"
    with serve_app_sync(StaticFiles(directory=str(directory), follow_symlink=True)) as origin:
        yield f"{origin}/sustainability_components.html"


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_sustainability_experimental_render(
    page: Page, view: VisualPage, dashboard_url: str, component_url: str, width: int, height: int
) -> None:
    requests: list[str] = []
    page.on(
        "request",
        lambda request: requests.append(request.url) if "/api/spend/v1/sustainability" in request.url else None,
    )
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    await page.get_by_text("Tax-adjusted implied draw rate", exact=True).wait_for()
    await page.locator('canvas[aria-label="Annual funding including taxes by day"]').wait_for()
    await expect(page.get_by_text("Experimental", exact=True)).to_be_visible()
    await expect(page.get_by_text("TODAY'S portfolio valuation", exact=False)).to_be_visible()
    await expect(page.get_by_text("Scenario 4: 4.5%", exact=True)).to_be_visible()
    await expect(page.get_by_role("region", name="Account history coverage")).to_have_count(0)
    await expect(page.get_by_text("$2,750", exact=True)).to_be_visible()
    scenario_marker = page.get_by_role("button", name="Scenario 1: 3% draw rate")
    await expect(scenario_marker).to_be_visible()
    await expect(scenario_marker).to_have_text("3%")
    await expect(page.get_by_text("MANDATORY", exact=True)).to_have_count(1)
    await expect(page.get_by_text("FLEXIBLE", exact=True)).to_have_count(1)
    await expect(page.get_by_text("PROVISIONAL", exact=True)).to_have_count(1)
    await expect(page.get_by_text("No other income is modeled.", exact=False)).to_be_visible()
    source_details = page.locator("details").filter(has_text="Synthetic investment source")
    await expect(page.get_by_text("Synthetic investment source", exact=True)).to_be_hidden()
    await source_details.locator("summary").click()
    await expect(page.get_by_text("Synthetic investment source", exact=True)).to_be_visible()
    await source_details.locator("summary").click()
    assert any(url.endswith("/api/spend/v1/sustainability/windows") for url in requests)
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-ready-{width}",
        label=f"{width}px synthetic ready estimate",
        full_page=True,
        animations="disabled",
    )

    history = page.get_by_role("region", name="Spending and funding history")
    await expect(history.get_by_label("Show 90-day average")).to_be_checked()
    await expect(history.get_by_text("Spending-only draw rate", exact=True)).to_have_count(0)
    include_taxes = history.get_by_label("Include withdrawal taxes in dollar amounts")
    await expect(include_taxes).to_be_checked()
    await include_taxes.uncheck()
    await expect(include_taxes).not_to_be_checked()
    await expect(history.get_by_text("Annual spending excluding taxes", exact=True)).to_be_visible()
    await expect(history.get_by_role("img", name="Annual spending excluding taxes by day")).to_be_visible()
    await view.capture(
        f"sustainability-spending-excluding-taxes-{width}",
        label=f"{width}px spending dollars excluding taxes with tax-inclusive withdrawal percentages",
        target=history,
        animations="disabled",
    )
    await include_taxes.check()
    await expect(history.get_by_role("img", name="Annual funding including taxes by day")).to_be_visible()

    await scenario_marker.hover()
    scenario_tooltip = page.get_by_role("tooltip").filter(has_text="Scenario 1: 3% draw rate")
    await expect_tooltip_rendered(scenario_tooltip)
    await expect(scenario_tooltip).to_contain_text("Scenario 1: 3% draw rate")
    await expect(scenario_tooltip).to_contain_text("Supported monthly spending (USD/month):")
    await expect(scenario_tooltip).to_contain_text("$2,750")
    await expect(scenario_tooltip).to_contain_text("1.5 percentage points above this scenario")
    await expect(scenario_tooltip).to_contain_text("After 12% modeled withdrawal tax.")
    gauge = page.get_by_role("region", name="Tax-adjusted implied draw rate")
    if width == 1280:
        await view.capture(
            "sustainability-scenario-tooltip-desktop",
            label="1280px scenario details opened by hovering the 3% marker",
            target=gauge,
            include=scenario_tooltip,
            animations="disabled",
        )
    await page.mouse.move(0, 0)
    await expect_tooltip_hidden(scenario_tooltip)
    await scenario_marker.focus()
    await page.keyboard.press("Tab")
    await page.keyboard.press("Shift+Tab")
    await expect(scenario_marker).to_be_focused()
    await expect_tooltip_rendered(scenario_tooltip)
    if width == 390:
        await view.capture(
            "sustainability-scenario-tooltip-mobile",
            label="390px scenario details opened from the 3% marker",
            target=gauge,
            include=scenario_tooltip,
            animations="disabled",
        )
        await page.keyboard.press("Escape")
        await expect_tooltip_hidden(scenario_tooltip)
    view.errors.assert_none(context="Sustainability")

    request_count = len(requests)
    await page.get_by_text("30 days", exact=True).click()
    await expect(page.get_by_text("30 of 30 days covered", exact=False)).to_be_visible()
    await expect(history.get_by_label("Show 90-day average")).to_be_checked()
    assert len(requests) == request_count
    view.errors.assert_none(context="Sustainability")

    # Keep the overview and cross-panel interactions above. Each help example
    # needs only the panel that owns the trigger and its portalled tooltip.
    await serve_windows(page, sustainability.view())
    for component, topic, explanation in [
        ("portfolio", "portfolio value", "Current net value is the denominator"),
        ("spending", "spending annualization", "Annualized from 90 covered complete days"),
        ("gauge", "scenario 1 comparison", "Current implied draw is 1.5 percentage points above this scenario."),
        ("gauge", "draw gauge scale", "Reference marks are comparisons, not safety thresholds or guarantees."),
    ]:
        await page.goto(f"{component_url}?{component}", wait_until="domcontentloaded")
        section = page.get_by_test_id("component")
        help_button = section.get_by_role("button", name=f"About {topic}", exact=True)
        await help_button.focus()
        tooltip = page.get_by_role("tooltip").filter(has_text=explanation)
        await expect_tooltip_rendered(tooltip)
        await view.capture(
            f"sustainability-help-{topic.replace(' ', '-')}-{width}",
            label=f"{width}px {topic} help",
            target=section,
            include=tooltip,
            animations="disabled",
        )
        await page.keyboard.press("Escape")
        await expect(tooltip).to_be_hidden()
    view.errors.assert_none(context="Sustainability help")


@pytest.mark.parametrize("scheme", ["light", "dark"])
async def test_sustainability_history_uses_distinct_colors(
    page: Page, view: VisualPage, component_url: str, scheme: Literal["light", "dark"]
) -> None:
    await page.emulate_media(color_scheme=scheme)
    await serve_windows(page, *(sustainability.window(days) for days in (30, 90, 365)))
    await page.goto(f"{component_url}?history", wait_until="domcontentloaded")
    history = page.get_by_role("region", name="Spending and funding history")
    canvas = history.get_by_role("img")
    await expect(canvas).to_be_visible()
    swatches = history.get_by_role("group", name="Visible history windows").locator('label span[aria-hidden="true"]')
    await expect(swatches).to_have_count(3)
    colors = await swatches.evaluate_all(
        """elements => elements.map(element =>
            getComputedStyle(element).borderTopColor.match(/[0-9]+/g).map(Number))"""
    )
    # Each average has a different dominant color channel, in window order.
    assert [color.index(max(color)) for color in colors] == [2, 0, 1]
    await page.wait_for_function(
        """colors => {
            const canvas = document.querySelector('canvas[aria-label="Annual funding including taxes by day"]');
            const pixels = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height).data;
            const remaining = new Set(colors.map(([r, g, b]) => (r << 16) | (g << 8) | b));
            for (let i = 0; i < pixels.length && remaining.size > 0; i += 4) {
                if (pixels[i + 3] === 255) {
                    remaining.delete((pixels[i] << 16) | (pixels[i + 1] << 8) | pixels[i + 2]);
                }
            }
            return remaining.size === 0;
        }""",
        arg=colors,
    )
    await history.scroll_into_view_if_needed()
    await view.capture(f"sustainability-history-colors-{scheme}", target=history)
    view.errors.assert_none(context="Sustainability history colors")


@pytest.mark.parametrize("width", [1280, 390])
async def test_sustainability_graph_visibility_is_independent_of_details(
    page: Page, view: VisualPage, dashboard_url: str, width: int
) -> None:
    await page.set_viewport_size({"width": width, "height": 960})
    await page.goto(f"{dashboard_url}/spending/sustainability", wait_until="domcontentloaded")
    history = page.get_by_role("region", name="Spending and funding history")
    details = page.get_by_role("region", name="Spending details", exact=True)
    canvas = history.get_by_role("img")
    await expect(canvas).to_be_visible()
    await canvas.evaluate("canvas => { canvas.dataset.preserved = 'yes'; }")
    await history.get_by_label("Show 90-day average").uncheck()
    await expect(details.get_by_role("heading", name="90-day estimate", exact=True)).to_be_visible()
    await details.get_by_text("30 days", exact=True).click()
    await expect(details.get_by_role("heading", name="30-day estimate", exact=True)).to_be_visible()
    await expect(details.get_by_text("$2,000", exact=True)).to_be_visible()
    await expect(history.get_by_label("Show 90-day average")).not_to_be_checked()
    async with page.expect_response(lambda response: response.url.endswith("/api/spend/v1/sustainability/windows")):
        await page.get_by_role("button", name="Refresh", exact=True).click()
    await expect(page.get_by_role("button", name="Refresh", exact=True)).to_be_enabled()
    await expect(history.get_by_label("Show 90-day average")).not_to_be_checked()
    await expect(canvas).to_have_attribute("data-preserved", "yes")
    await expect(page.get_by_role("region", name="Portfolio used in the estimate")).to_have_count(1)
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-independent-window-controls-{width}",
        label=f"{width}px 30-day details with the 90-day graph curve hidden",
        full_page=True,
        animations="disabled",
    )
    await history.get_by_label("Show 30-day average").uncheck()
    await history.get_by_label("Show 365-day average").uncheck()
    await expect(history.get_by_role("img")).to_have_count(0)
    await expect(details.get_by_role("heading", name="30-day estimate", exact=True)).to_be_visible()
    await history.get_by_label("Show 90-day average").check()
    await expect(history.get_by_role("img")).to_be_visible()
    view.errors.assert_none(context="Independent sustainability controls")


@pytest.mark.parametrize("width", [1280, 390])
async def test_sustainability_shorter_curve_survives_missing_yearly_history(
    page: Page, view: VisualPage, dashboard_url: str, width: int
) -> None:
    yearly = sustainability.with_history(sustainability.view(window_days=365), [])
    await serve_windows(page, sustainability.window(30), sustainability.view(), yearly)
    await page.set_viewport_size({"width": width, "height": 960})
    await page.goto(f"{dashboard_url}/spending/sustainability?window_days=365", wait_until="domcontentloaded")
    history = page.get_by_role("region", name="Spending and funding history")
    await expect(history.get_by_role("img")).to_be_visible()
    await expect(page.get_by_text("Partial window · 90/365 days", exact=True)).to_be_visible()
    await expect(history.get_by_text("History requires at least 365 consecutive days", exact=False)).to_be_visible()
    await view.capture(
        f"sustainability-missing-yearly-history-{width}",
        label=f"{width}px shorter moving averages remain available with missing yearly history",
        full_page=True,
        animations="disabled",
    )
    view.errors.assert_none(context="Missing yearly sustainability history")


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844), (320, 720)])
async def test_sustainability_shared_history_tooltip_dates(
    page: Page, view: VisualPage, component_url: str, width: int, height: int
) -> None:
    await serve_windows(page, *sustainability.single_point_windows())
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{component_url}?history", wait_until="domcontentloaded")
    history = page.get_by_role("region", name="Spending and funding history")
    canvas = history.get_by_role("img", name="Annual funding including taxes by day")
    await expect(canvas).to_be_visible()
    await fit_viewport_to_page(page, width)
    bounds = await canvas.bounding_box()
    assert bounds is not None
    await canvas.hover(position={"x": bounds["width"] / 2, "y": bounds["height"] / 2})
    tooltip = page.get_by_role("tooltip", name="History ending October 14, 2026")
    await expect(tooltip).to_be_visible()
    await expect(tooltip).to_contain_text("30-day average · from Sep 15, 2026")
    await expect(tooltip).to_contain_text("90-day average · from Jul 17, 2026")
    await expect(tooltip).to_contain_text("365-day average · from Oct 15, 2025")
    await expect(tooltip).not_to_contain_text("day window")
    await expect_tooltip_rendered(tooltip)
    for x_fraction, y_fraction in ((0.2, 0.25), (0.5, 0.5), (0.8, 0.75)):
        bounds = await canvas.bounding_box()
        assert bounds is not None
        x, y = bounds["width"] * x_fraction, bounds["height"] * y_fraction
        await canvas.hover(position={"x": x, "y": y})
        bounds = await canvas.bounding_box()
        box = await tooltip.bounding_box()
        assert bounds is not None
        assert box is not None
        cursor_x, cursor_y = bounds["x"] + x, bounds["y"] + y
        assert not (
            box["x"] <= cursor_x <= box["x"] + box["width"] and box["y"] <= cursor_y <= box["y"] + box["height"]
        ), "history tooltip covers the pointer"
        await expect_tooltip_rendered(tooltip)
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-shared-history-tooltip-{width}",
        label=f"{width}px common endpoint and each average's inclusive start date",
        target=history,
        include=tooltip,
        animations="disabled",
    )
    view.errors.assert_none(context="Sustainability shared history tooltip")


async def test_sustainability_history_tooltip_on_touch(touch_page: Page, dashboard_url: str) -> None:
    await serve_windows(touch_page, *sustainability.single_point_windows())
    await touch_page.goto(f"{dashboard_url}/spending/sustainability", wait_until="domcontentloaded")
    canvas = touch_page.get_by_role("img", name="Annual funding including taxes by day")
    await expect(canvas).to_be_visible()
    bounds = await canvas.bounding_box()
    assert bounds is not None
    await canvas.scroll_into_view_if_needed()
    bounds = await canvas.bounding_box()
    assert bounds is not None
    await canvas.evaluate("""element => {
      const rect = element.getBoundingClientRect();
      const touch = new Touch({identifier: 1, target: element,
        clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2});
      element.dispatchEvent(new TouchEvent('touchstart', {
        bubbles: true, cancelable: true, touches: [touch], targetTouches: [touch], changedTouches: [touch]
      }));
    }""")
    tooltip = touch_page.get_by_role("tooltip", name="History ending October 14, 2026")
    await expect_tooltip_rendered(tooltip)


@pytest.mark.parametrize("width", [1280, 390])
async def test_sustainability_window_survives_reload_and_history(page: Page, dashboard_url: str, width: int) -> None:
    requests: list[str] = []
    page.on(
        "request",
        lambda request: requests.append(request.url) if "/api/spend/v1/sustainability" in request.url else None,
    )
    await page.set_viewport_size({"width": width, "height": 960})
    await page.goto(f"{dashboard_url}/spending/sustainability?window_days=30", wait_until="domcontentloaded")
    await expect(page.get_by_text("30 of 30 days covered", exact=False)).to_be_visible()
    assert requests
    assert all(url.endswith("/api/spend/v1/sustainability/windows") for url in requests)
    await page.get_by_text("90 days", exact=True).click()
    await expect(page).to_have_url(f"{dashboard_url}/spending/sustainability?window_days=90")
    await expect(page.get_by_text("90 of 90 days covered", exact=False)).to_be_visible()
    await page.reload(wait_until="domcontentloaded")
    await expect(page.get_by_text("90 of 90 days covered", exact=False)).to_be_visible()
    await page.go_back()
    await expect(page.get_by_text("30 of 30 days covered", exact=False)).to_be_visible()
    await expect(page).to_have_url(f"{dashboard_url}/spending/sustainability?window_days=30")
    await page.go_forward()
    await expect(page.get_by_text("90 of 90 days covered", exact=False)).to_be_visible()
    await expect(page).to_have_url(f"{dashboard_url}/spending/sustainability?window_days=90")


@pytest.mark.parametrize("value", ["", "garbage", "-30", "1.5", "7", "9007199254740992"])
async def test_sustainability_invalid_url_window_uses_default(page: Page, dashboard_url: str, value: str) -> None:
    await page.goto(f"{dashboard_url}/spending/sustainability?window_days={value}", wait_until="domcontentloaded")
    await expect(page.get_by_text("90 of 90 days covered", exact=False)).to_be_visible()
    await expect(page).to_have_url(f"{dashboard_url}/spending/sustainability?window_days=90")


@pytest.mark.parametrize("width", [1280, 390])
async def test_sustainability_loading_preserves_layout(
    page: Page, view: VisualPage, dashboard_url: str, width: int
) -> None:
    response_ready = asyncio.Event()
    request_started = asyncio.Event()

    async def delay_estimate(route: Route) -> None:
        request_started.set()
        await response_ready.wait()
        await route.continue_()

    await page.route(WINDOWS_ROUTE, delay_estimate)
    await page.set_viewport_size({"width": width, "height": 960})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    await request_started.wait()
    skeleton = page.get_by_role("status", name="Loading sustainability estimate")
    await expect(skeleton).to_be_visible()
    await expect(page.get_by_text("Loading estimate…", exact=True)).to_have_count(0)
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-initial-loading-{width}",
        label=f"{width}px initial loading skeleton",
        full_page=True,
        animations="disabled",
    )
    response_ready.set()
    await expect(skeleton).to_be_hidden()
    await expect(page.get_by_text("90 of 90 days covered", exact=False)).to_be_visible()
    request_started.clear()
    await page.get_by_text("30 days", exact=True).click()
    await expect(page.get_by_text("30 of 30 days covered", exact=False)).to_be_visible()
    await expect(skeleton).to_be_hidden()
    assert not request_started.is_set()

    response_ready.clear()
    request_started.clear()
    await page.get_by_role("button", name="Refresh", exact=True).click()
    await request_started.wait()
    await expect(skeleton).to_be_hidden()
    await expect(page.get_by_text("30 of 30 days covered", exact=False)).to_be_visible()
    await expect(page.get_by_role("img", name="Annual funding including taxes by day")).to_be_visible()
    response_ready.set()
    await expect(page.get_by_role("button", name="Refresh", exact=True)).to_be_enabled()
    view.errors.assert_none(context="Sustainability loading")


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_sustainability_partial_window_has_no_startup_chart(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await serve_windows(page, sustainability.partial_window())
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    await expect(page.get_by_text("Partial window · 45/90 days", exact=True)).to_be_visible()
    await expect(page.get_by_text("History requires at least 90 consecutive days", exact=False)).to_be_visible()
    await expect(page.locator('canvas[aria-label="Annual funding including taxes by day"]')).to_have_count(0)
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-partial-window-{width}",
        label=f"{width}px partial headline with no incomplete rolling-window chart",
        full_page=True,
        animations="disabled",
    )
    view.errors.assert_none(context="Sustainability partial window")


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_sustainability_account_history_coverage_render(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await serve_windows(page, sustainability.with_partial_account_history())
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    await expect(page.get_by_text("Partial window · 44/90 days", exact=True)).to_be_visible()
    await expect(page.locator('canvas[aria-label="Annual funding including taxes by day"]')).to_have_count(0)

    coverage = page.get_by_role("region", name="Account history coverage")
    await expect(coverage).to_be_visible()
    await expect(coverage.get_by_role("alert")).to_contain_text("Missing history stays unknown")
    await expect(coverage.get_by_role("alert")).to_contain_text("Example checking (43 days unavailable)")
    await expect(coverage.get_by_role("alert")).to_contain_text("Example card (29 days unavailable)")
    await expect(coverage.get_by_text("Coverage evidence for 2 accounts", exact=True)).to_be_visible()

    await expect(coverage.get_by_text("Approximate opening range: 2026-07-20 to 2026-07-27", exact=True)).to_be_hidden()
    await coverage.locator("details").first.locator(":scope > summary").click()
    account_rows = coverage.locator("details details")
    checking = account_rows.filter(has_text="Example checking")
    await checking.locator("summary").click()
    await expect(
        checking.get_by_text("Approximate opening range: 2026-07-20 to 2026-07-27", exact=True)
    ).to_be_visible()
    await expect(
        checking.get_by_text("Evidence: Synthetic account archive · as of 2026-10-14.", exact=False)
    ).to_be_visible()
    await expect(
        checking.get_by_text("Inferred history boundary from first recorded transaction: 2026-09-01", exact=True)
    ).to_be_visible()

    card = account_rows.filter(has_text="Example card")
    await card.locator("summary").click()
    await expect(card.get_by_text("Documented complete history from 2026-08-15", exact=True)).to_be_visible()
    await expect(
        card.get_by_text("Evidence: Synthetic statement archive · as of 2026-10-14.", exact=False)
    ).to_be_visible()
    await expect(card.get_by_text("First recorded transaction: 2026-08-15.", exact=True)).to_be_visible()
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    view.errors.assert_none(context="Sustainability account history coverage")
    await view.capture(
        f"sustainability-account-history-coverage-{width}",
        label=f"{width}px partial requested window with inferred and documented account history",
        full_page=True,
        animations="disabled",
    )


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_sustainability_history_survives_current_coverage_gap(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    await serve_windows(page, sustainability.with_historical_coverage_gap())
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    await expect(page.get_by_role("alert").get_by_text("Estimate unavailable", exact=False)).to_be_visible()
    await expect(page.get_by_text("0 of 90 days covered · 2026-07-17 through 2026-10-14", exact=False)).to_be_visible()
    await expect(page.get_by_text("Valuation available", exact=True)).to_be_visible()
    await expect(page.get_by_text("Withdrawal taxes: 12% modeled", exact=True)).to_be_visible()
    coverage = page.get_by_role("region", name="Account history coverage")
    await expect(coverage.get_by_role("alert")).to_contain_text("Example new account (5 days unavailable)")

    history = page.get_by_role("region", name="Spending and funding history")
    await expect(history.get_by_label("Show 90-day average")).to_be_checked()
    await expect(history.get_by_role("img", name="Annual funding including taxes by day")).to_be_visible()
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    view.errors.assert_none(context="Sustainability current coverage gap with historical values")
    await view.capture(
        f"sustainability-history-current-coverage-gap-{width}",
        label=f"{width}px older complete history with a current unavailable coverage gap",
        full_page=True,
        animations="disabled",
    )


async def test_sustainability_scenario_marker_supports_touch(touch_view: VisualPage, dashboard_url: str) -> None:
    touch_page = touch_view.page

    await serve_windows(touch_page, sustainability.view())
    await touch_page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(touch_page, "Sustainability")
    marker = touch_page.get_by_role("button", name="Scenario 1: 3% draw rate")
    await expect(marker).to_be_visible()
    await marker.tap()
    tooltip = touch_page.get_by_role("tooltip")
    await expect_tooltip_rendered(tooltip)
    await expect(tooltip).to_contain_text("Scenario 1: 3% draw rate")
    await expect(tooltip).to_contain_text("Supported monthly spending (USD/month):")
    await expect(tooltip).to_contain_text("After 12% modeled withdrawal tax.")
    gauge = touch_page.get_by_role("region", name="Tax-adjusted implied draw rate")
    await touch_view.capture(
        "sustainability-scenario-touch-tooltip",
        label="Scenario details opened by tapping the 3% marker",
        target=gauge,
        include=tooltip,
        animations="disabled",
    )
    await touch_page.get_by_role("heading", name="Spending and funding history", exact=True).tap()
    await expect_tooltip_hidden(tooltip)
    await marker.tap()
    await expect_tooltip_rendered(tooltip)
    await marker.tap()
    await expect_tooltip_hidden(tooltip)
    await marker.tap()
    await expect_tooltip_rendered(tooltip)
    await touch_page.keyboard.press("Escape")
    await expect_tooltip_hidden(tooltip)


async def test_sustainability_short_gauge_fill_render(page: Page, view: VisualPage, component_url: str) -> None:
    await serve_windows(page, sustainability.view("low_draw"))
    await page.goto(f"{component_url}?gauge", wait_until="domcontentloaded")
    gauge = page.get_by_role("region", name="Tax-adjusted implied draw rate")
    await expect(gauge.get_by_text("0.5%", exact=True)).to_be_visible()
    await expect(gauge.get_by_role("button", name="Scenario 1: 3% draw rate")).to_be_visible()
    await view.capture(
        "sustainability-short-gauge-fill",
        label="Short implied draw gauge in its production desktop column",
        target=gauge,
        animations="disabled",
    )
    view.errors.assert_none(context="Standalone sustainability short fill")


async def test_sustainability_scenario_tooltip_explains_unmodeled_tax(
    page: Page, view: VisualPage, dashboard_url: str
) -> None:
    await serve_windows(page, sustainability.view("tax_unmodeled"))
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    gauge = page.get_by_role("region", name="Tax-adjusted implied draw rate")
    await expect(gauge.get_by_text("Unavailable", exact=True).first).to_be_visible()
    await expect(page.get_by_text("Spending-only implied draw rate", exact=False)).to_have_count(0)
    marker = page.get_by_role("button", name="Scenario 1: 3% draw rate")
    await marker.hover()
    tooltip = page.get_by_role("tooltip")
    await expect(tooltip).to_contain_text("Supported monthly spending (USD/month):")
    await expect(tooltip).to_contain_text("Unavailable")
    await expect(tooltip).to_contain_text("Current draw rate is unavailable.")
    await expect(tooltip).to_contain_text("Spending comparison unavailable; withdrawal taxes are not modeled.")
    await page.mouse.move(0, 0)
    history = page.get_by_role("region", name="Spending and funding history")
    await expect(history.get_by_label("Include withdrawal taxes in dollar amounts")).to_be_disabled()
    await expect(history.get_by_label("Include withdrawal taxes in dollar amounts")).not_to_be_checked()
    await expect(history.get_by_role("img", name="Annual spending excluding taxes by day")).to_be_visible()
    await expect(history.get_by_text("Reference withdrawal scenarios", exact=True)).to_have_count(0)
    await view.capture(
        "sustainability-spending-without-tax-model",
        label="Consumption dollars available while tax-inclusive funding rates remain unavailable",
        full_page=True,
        animations="disabled",
    )
    view.errors.assert_none(context="Sustainability with unmodeled tax")


@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_sustainability_provisional_reversal_keeps_estimate_and_marks_history(
    page: Page, view: VisualPage, dashboard_url: str, width: int, height: int
) -> None:
    provisional = sustainability.view("provisional")
    await serve_windows(page, sustainability.with_history(provisional, provisional.history[-1:]))
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")

    await expect(page.get_by_text("Provisional", exact=True).first).to_be_visible()
    warning = page.get_by_role("alert").filter(has_text="Ordinary accounting remains in this estimate")
    await expect(warning).to_contain_text("while a reversal is unverified")
    reversal_issue = page.get_by_role("alert").filter(has_text="Review the unverified reversal")
    await expect(reversal_issue).to_be_visible()

    gauge = page.get_by_role("region", name="Tax-adjusted implied draw rate")
    await expect(gauge).to_be_visible()
    await expect(gauge).to_contain_text("4.5%")
    await expect(gauge).to_contain_text("$56,262")
    composition = page.get_by_role("region", name="Spending in this window")
    await expect(composition).to_be_visible()
    await expect(composition.get_by_text("$12,200", exact=True)).to_be_visible()

    history = page.get_by_role("region", name="Spending and funding history")
    canvas = history.get_by_role("img", name="Annual funding including taxes by day")
    await expect(canvas).to_be_visible()
    await fit_viewport_to_page(page, width)
    bounds = await canvas.bounding_box()
    assert bounds is not None
    await canvas.hover(position={"x": bounds["width"] / 2, "y": bounds["height"] / 2})
    tooltip = page.get_by_role("tooltip", name="History ending October 14, 2026")
    await expect(tooltip).to_be_visible()
    await expect(tooltip).to_contain_text("Provisional point: a reversal is unverified")

    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-provisional-reversal-{width}",
        label=f"{width}px provisional reversal estimate with retained funding and marked history",
        full_page=True,
        animations="disabled",
    )

    historical = sustainability.view()
    provisional_point = historical.history[-1].model_copy(update={"status": ReportStatus.PROVISIONAL})
    historical = sustainability.with_history(
        historical,
        [provisional_point],
        issues=[
            "Historical chart: Review the unverified reversal and confirm its classification before relying on this point."
        ],
    )
    await page.unroute(WINDOWS_ROUTE)
    await serve_windows(page, historical)
    await page.reload(wait_until="domcontentloaded")
    await expect(page.get_by_text("Provisional", exact=True)).to_have_count(0)
    historical_issue = page.get_by_role("alert").filter(has_text="Historical chart: Review the unverified reversal")
    await expect(historical_issue).to_be_visible()
    await expect(page.get_by_role("region", name="Tax-adjusted implied draw rate")).to_contain_text("$56,262")
    history = page.get_by_role("region", name="Spending and funding history")
    canvas = history.get_by_role("img", name="Annual funding including taxes by day")
    await expect(canvas).to_be_visible()
    bounds = await canvas.bounding_box()
    assert bounds is not None
    await canvas.hover(position={"x": bounds["width"] / 2, "y": bounds["height"] / 2})
    tooltip = page.get_by_role("tooltip", name="History ending October 14, 2026")
    await expect(tooltip).to_contain_text("Provisional point: a reversal is unverified")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    view.errors.assert_none(context="Provisional sustainability estimate")


@pytest.mark.parametrize("variant", ["stale", "unavailable"])
@pytest.mark.parametrize(("width", "height"), [(1280, 960), (390, 844)])
async def test_sustainability_stale_and_unavailable_render(
    page: Page, view: VisualPage, dashboard_url: str, variant: Literal["stale", "unavailable"], width: int, height: int
) -> None:
    await serve_windows(page, sustainability.view(variant))
    await page.set_viewport_size({"width": width, "height": height})
    await page.goto(f"{dashboard_url}/spending", wait_until="domcontentloaded")
    await select_spend_page(page, "Sustainability")
    await page.get_by_role("alert").get_by_text("Withdrawal rate unavailable", exact=False).wait_for()
    await expect(page.get_by_text("Portfolio used in the estimate", exact=True)).to_be_visible()
    await expect(page.get_by_text("Valuation unavailable", exact=True)).to_be_visible()
    await expect(page.get_by_text("ANNUALIZED SPENDING", exact=True)).to_be_visible()
    await expect(page.get_by_text("$49,511", exact=True)).to_be_visible()
    await expect(page.locator('[role="img"][aria-label*="gauge"]')).to_have_count(0)
    history = page.get_by_role("region", name="Spending and funding history")
    await expect(history.get_by_role("img", name="Annual funding including taxes by day")).to_be_visible()
    await expect(history.get_by_text("Portfolio value is unavailable or non-positive", exact=False)).to_be_visible()
    await expect(history.get_by_text("Reference withdrawal scenarios", exact=True)).to_have_count(0)
    await history.get_by_label("Include withdrawal taxes in dollar amounts").uncheck()
    await expect(history.get_by_role("img", name="Annual spending excluding taxes by day")).to_be_visible()
    await history.get_by_label("Include withdrawal taxes in dollar amounts").check()
    if width == 1280:
        canvas = history.get_by_role("img", name="Annual funding including taxes by day")
        bounds = await canvas.bounding_box()
        assert bounds is not None
        await canvas.hover(position={"x": bounds["width"] / 2, "y": bounds["height"] / 2})
        tooltip = page.get_by_role("tooltip", name="History ending October 13, 2026")
        await expect(tooltip).to_contain_text("Spending (excl. tax): $48,500")
        await expect(tooltip).to_contain_text("Funding (incl. tax): $55,114")
        await expect(tooltip).to_contain_text("Withdrawal rate: unavailable")
        await page.mouse.move(0, 0)
    if variant == "stale":
        await page.get_by_text("Synthetic valuation has not refreshed recently.", exact=True).wait_for()
        await expect(page.get_by_text("46 days old", exact=False)).to_be_visible()
        await expect(page.get_by_text("90-day estimate issues", exact=True)).to_be_visible()
    else:
        await expect(page.get_by_text("Synthetic investment source", exact=True)).to_be_visible()
        await expect(page.get_by_text("Synthetic cash source", exact=True)).to_be_visible()
    view.errors.assert_none(context="Sustainability")
    assert await page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    await view.capture(
        f"sustainability-{variant}-{width}",
        label=f"{width}px synthetic {variant} data",
        full_page=True,
        animations="disabled",
    )


if __name__ == "__main__":
    pytest_bazel.main()
