"""Shared browser fixtures, helpers and the synthetic Spend app server for the Spend visual tests."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator, Iterator
from contextlib import asynccontextmanager
from datetime import UTC, datetime
from pathlib import Path

import pytest
from fastapi import FastAPI
from fastapi.responses import FileResponse, Response, StreamingResponse
from fastapi.staticfiles import StaticFiles
from playwright.async_api import Page, Playwright, ViewportSize
from python.runfiles import Runfiles

from dashboard.aiquota.models import AllQuotas, FetchSuccess, ProviderFetch, ProviderQuota, QuotaWindow
from dashboard.aiquota.render.view_model import to_view
from dashboard.frontend.spend.testing import spending, transactions
from devinfra.testing.output_writer import BoundTestOutputs
from finance.plaid.spend.allowance import EstimatePeriodId
from finance.plaid.spend.models import SpendTransactionsView, SpendView
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.testing import dashboard
from testing.asgi import serve_app_sync
from testing.frontend_visual.capture import VisualPage, open_visual_page
from testing.frontend_visual.context import deterministic_browser_context

# pytest_plugins loads util.playwright by name; Gazelle cannot see the dependency.
# gazelle:include_dep //util:playwright


FROZEN_NOW_MS = int(datetime(2026, 10, 15, tzinfo=UTC).timestamp() * 1000)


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
def page(view: VisualPage) -> Page:
    return view.page


@pytest.fixture(scope="module")
def dashboard_url(runfiles: Runfiles) -> Iterator[str]:
    ui_dir = Path(str(runfiles.root() / "ducktape/dashboard/frontend/dist/index.html")).parent
    app = FastAPI()

    @app.get("/")
    @app.get("/aiquota")
    @app.get("/spending")
    @app.get("/spending/transactions")
    def index() -> FileResponse:
        return FileResponse(ui_dir / "index.html")

    app.add_api_route("/api/spend/v2/view", dashboard.spend_view, methods=["GET"], response_model=SpendView)

    @app.get("/api/session")
    def session() -> Response:
        return Response(status_code=200)

    app.add_api_route(
        "/api/spend/v2/transactions", transactions.view, methods=["GET"], response_model=SpendTransactionsView
    )

    @app.get("/api/spend/v1/spending-history", response_model=PaceHistory)
    def spending_history(history_days: int) -> PaceHistory:
        return spending.history(history_days)

    @app.get("/api/spend/v2/events")
    async def events(estimate_period_id: EstimatePeriodId | None = None) -> StreamingResponse:
        async def updates() -> AsyncIterator[str]:
            view = dashboard.spend_view(estimate_period_id=estimate_period_id)
            yield f"event: view\ndata: {view.model_dump_json()}\n\n"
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
