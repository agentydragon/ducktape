"""Shared browser fixtures, helpers and the synthetic Spend app server for the Spend visual tests."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator, Iterator
from contextlib import asynccontextmanager
from datetime import UTC, date, datetime, timedelta
from pathlib import Path

import pytest
from fastapi import FastAPI
from fastapi.responses import FileResponse, Response, StreamingResponse
from fastapi.staticfiles import StaticFiles
from playwright.async_api import Locator, Page, Playwright, Route, ViewportSize, expect
from python.runfiles import Runfiles

from dashboard.aiquota.models import AllQuotas, FetchSuccess, ProviderFetch, ProviderQuota, QuotaWindow
from dashboard.aiquota.render.view_model import to_view
from dashboard.frontend.spend.testing import sustainability, transactions
from devinfra.testing.output_writer import BoundTestOutputs
from finance.plaid.spend.account_history import AccountHistory, CoverageGap, DocumentedHistory
from finance.plaid.spend.allowance import EstimatePeriodId
from finance.plaid.spend.models import SpendConfigurationView, SpendTransactionsView, SpendView
from finance.plaid.spend.pace_history import pace_history
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.sustainability import SustainabilityDashboard, SustainabilityView
from finance.plaid.spend.testing import dashboard, ledger
from testing.asgi import serve_app_sync
from testing.frontend_visual.capture import VisualPage, open_visual_page
from testing.frontend_visual.context import deterministic_browser_context

# pytest_plugins loads util.playwright by name; Gazelle cannot see the dependency.
# gazelle:include_dep //util:playwright


FROZEN_NOW_MS = int(datetime(2026, 10, 15, tzinfo=UTC).timestamp() * 1000)


WINDOWS_ROUTE = "**/api/spend/v1/sustainability/windows"


@asynccontextmanager
async def spend_view(
    playwright: Playwright, test_outputs: BoundTestOutputs, viewport: ViewportSize, *, has_touch: bool = False
) -> AsyncIterator[VisualPage]:
    async with (
        deterministic_browser_context(
            playwright, viewport=viewport, frozen_now_ms=FROZEN_NOW_MS, has_touch=has_touch
        ) as context,
        open_visual_page(context, test_outputs, title="Spend", trace=True) as view,
    ):
        yield view


@pytest.fixture
async def view(playwright: Playwright, test_outputs: BoundTestOutputs) -> AsyncIterator[VisualPage]:
    async with spend_view(playwright, test_outputs, {"width": 1280, "height": 960}) as view:
        yield view


@pytest.fixture
async def touch_view(playwright: Playwright, test_outputs: BoundTestOutputs) -> AsyncIterator[VisualPage]:
    async with spend_view(playwright, test_outputs, {"width": 390, "height": 844}, has_touch=True) as view:
        yield view


@pytest.fixture
def page(view: VisualPage) -> Page:
    return view.page


@pytest.fixture
def touch_page(touch_view: VisualPage) -> Page:
    return touch_view.page


async def expand_accordion(control: Locator) -> None:
    await control.click()
    await expect(control).to_have_attribute("aria-expanded", "true")
    panel_id = await control.get_attribute("aria-controls")
    assert panel_id is not None
    # Wait for this panel's full content height, not unrelated page animations.
    await control.page.wait_for_function(
        """id => {
            const panel = document.getElementById(id);
            if (!panel || panel.getBoundingClientRect().height === 0) return false;
            const expanding = panel.getAnimations().some(animation =>
                animation instanceof CSSTransition && animation.transitionProperty === "height"
                && animation.playState !== "finished");
            return !expanding && panel.scrollHeight <= panel.clientHeight + 1;
        }""",
        arg=panel_id,
    )


async def select_spend_page(page: Page, label: str) -> None:
    navigation_button = page.get_by_role("button", name="Open page navigation")
    if await navigation_button.is_visible():
        await navigation_button.click()
        await page.get_by_role("menuitem", name=label).click()
    else:
        await page.get_by_role("tab", name=label).click()


async def expect_tooltip_rendered(tooltip: Locator) -> None:
    await expect(tooltip).to_be_visible()
    await expect(tooltip).to_have_css("opacity", "1")
    fits_viewport = await tooltip.evaluate(
        """(element) => {
          const rect = element.getBoundingClientRect();
          return rect.width > 0 && rect.height > 0 && rect.top >= 0 && rect.left >= 0 &&
            rect.bottom <= window.innerHeight && rect.right <= window.innerWidth;
        }"""
    )
    assert fits_viewport, "tooltip is clipped by the viewport"


async def expect_tooltip_hidden(tooltip: Locator) -> None:
    await expect(tooltip).to_be_hidden()


async def serve_windows(page: Page, *windows: SustainabilityView) -> None:
    payload = sustainability.dashboard(*windows).model_dump(mode="json")

    async def respond(route: Route) -> None:
        await route.fulfill(json=payload)

    await page.route(WINDOWS_ROUTE, respond)


@pytest.fixture(scope="module")
def dashboard_url(runfiles: Runfiles) -> Iterator[str]:
    ui_dir = Path(str(runfiles.root() / "ducktape/dashboard/frontend/dist/index.html")).parent
    app = FastAPI()

    @app.get("/")
    @app.get("/aiquota")
    @app.get("/spending")
    @app.get("/spending/transactions")
    @app.get("/spending/configuration")
    @app.get("/spending/sustainability")
    @app.get("/spending/net-worth")
    def index() -> FileResponse:
        return FileResponse(ui_dir / "index.html")

    app.add_api_route("/api/spend/v2/view", dashboard.spend_view, methods=["GET"], response_model=SpendView)

    @app.get("/api/session")
    def session() -> Response:
        return Response(status_code=200)

    app.add_api_route(
        "/api/spend/v1/configuration", dashboard.configuration, methods=["GET"], response_model=SpendConfigurationView
    )
    app.add_api_route(
        "/api/spend/v2/transactions", transactions.view, methods=["GET"], response_model=SpendTransactionsView
    )

    @app.get("/api/spend/v1/spending-history", response_model=PaceHistory)
    def spending_history(history_days: int, partial: bool = False) -> PaceHistory:
        scenario = dashboard.scenario()
        assert scenario.configuration.allowance is not None
        return pace_history(
            scenario.configuration.allowance,
            scenario.transactions,
            time_zone=scenario.configuration.time_zone,
            now=ledger.NOW,
            last_synced_at=ledger.LAST_SYNCED,
            account_history={
                account: AccountHistory(
                    coverage=DocumentedHistory(
                        complete_from=date(2025, 1, 1), source="Synthetic fixture", as_of=ledger.NOW.date()
                    )
                )
                for account in scenario.configuration.allowance.spending_account_ids
            },
            history_days=history_days,
            coverage_gaps={ledger.CARD: [CoverageGap(ledger.NOW.date() - timedelta(days=4))]} if partial else None,
        )

    @app.get("/api/spend/v2/events")
    async def events(
        estimate_period_id: EstimatePeriodId | None = None, warmup: bool = False, partial: bool = False
    ) -> StreamingResponse:
        async def updates() -> AsyncIterator[str]:
            view = dashboard.spend_view(warmup=warmup, estimate_period_id=estimate_period_id)
            payload = view.model_dump(mode="json")
            if partial:
                payload["spending"] = {
                    "status": "partial",
                    "account_issues": [{"account_label": "Example Checking", "reason": "detached"}],
                    "recent": payload["spending"]["recent"],
                }
            yield f"event: view\ndata: {json.dumps(payload)}\n\n"
            yield (
                "event: health\ndata: "
                + json.dumps(
                    {
                        "source": "spend",
                        "status": "healthy",
                        "detail": "",
                        "observed_at": view.observed_at.isoformat() if view.observed_at else None,
                        "freshness": "current",
                        "waiting": False,
                    }
                )
                + "\n\n"
            )
            while True:
                await asyncio.sleep(60)
                yield ": keepalive\n\n"

        return StreamingResponse(updates(), media_type="text/event-stream")

    @app.get("/api/spend/v1/sustainability/windows")
    def sustainability_windows() -> SustainabilityDashboard:
        return sustainability.dashboard(*(sustainability.window(days) for days in (30, 90, 365)))

    @app.get("/api/quota/v1/events")
    async def quota_events() -> StreamingResponse:
        async def updates() -> AsyncIterator[str]:
            now = datetime.fromtimestamp(FROZEN_NOW_MS / 1000, UTC)
            quotas = AllQuotas(
                fetched_at=now,
                providers=[
                    ProviderQuota(
                        provider="codex",
                        last_output=ProviderFetch(
                            fetched_at=now,
                            result=FetchSuccess(
                                windows=[QuotaWindow(used_percent=30, reset_seconds=9000, window_seconds=18000)]
                            ),
                        ),
                    )
                ],
            )
            yield f"event: view\ndata: {to_view(quotas, now).model_dump_json()}\n\n"
            yield (
                "event: health\ndata: "
                + json.dumps(
                    {
                        "source": "quota",
                        "status": "healthy",
                        "detail": "",
                        "observed_at": now.isoformat(),
                        "freshness": "current",
                        "waiting": False,
                    }
                )
                + "\n\n"
            )
            await asyncio.Event().wait()

        return StreamingResponse(updates(), media_type="text/event-stream")

    @app.get("/favicon.ico")
    def favicon() -> Response:
        return Response(status_code=204)

    app.mount("/static", StaticFiles(directory=ui_dir))
    with serve_app_sync(app) as url:
        yield url
