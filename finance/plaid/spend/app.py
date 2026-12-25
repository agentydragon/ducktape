"""Spending HTTP routes and the PostgreSQL view event stream."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncGenerator, Awaitable, Callable
from datetime import UTC, datetime
from typing import Annotated, cast

from fastapi import APIRouter, Depends, HTTPException, Query, Request
from fastapi.responses import Response, StreamingResponse

from finance.plaid.spend.allowance import EstimatePeriodId, PeriodId, TransactionPeriodId
from finance.plaid.spend.models import SpendConfigurationView, SpendTransactionsView, SpendView
from finance.plaid.spend.net_worth import NetWorthHistory
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.sustainability import SustainabilityDashboard, SustainabilityView


async def _spend_service(request: Request) -> SpendService:
    return cast(SpendService, request.app.state.spend_service)


SpendReader = Annotated[SpendService, Depends(_spend_service)]


def build_router(
    *, authorize: Callable[[Request], Awaitable[None]], authorize_summary: Callable[[Request], Awaitable[None]]
) -> APIRouter:
    router = APIRouter(prefix="/api/spend")
    spend_access = [Depends(authorize)]
    summary_access = [Depends(authorize_summary)]

    @router.get("/v2/view", response_model=SpendView, dependencies=summary_access)
    async def get_view(reader: SpendReader, estimate_period_id: EstimatePeriodId | None = None) -> SpendView:
        return await reader.read_view(estimate_period_id=estimate_period_id)

    @router.get("/v1/configuration", response_model=SpendConfigurationView, dependencies=spend_access)
    async def get_configuration(reader: SpendReader) -> SpendConfigurationView:
        return reader.read_configuration()

    @router.get("/v2/transactions", response_model=SpendTransactionsView, dependencies=spend_access)
    async def get_transactions(
        reader: SpendReader, period: TransactionPeriodId = PeriodId.ROLLING_30D
    ) -> SpendTransactionsView:
        return await reader.read_transactions(period)

    @router.get("/v1/pace-history", response_model=PaceHistory | None, dependencies=summary_access)
    async def get_pace_history(reader: SpendReader) -> PaceHistory | None:
        # Preserve the existing desktop endpoint's fixed 30-day contract.
        return await reader.read_pace_history(history_days=30)

    @router.get("/v1/spending-history", response_model=PaceHistory | None, dependencies=spend_access)
    async def get_spending_history(reader: SpendReader, history_days: int) -> PaceHistory | None:
        if history_days not in (7, 30, 90, 365):
            raise HTTPException(status_code=422, detail="history_days must be 7, 30, 90, or 365")
        return await reader.read_pace_history(history_days=history_days)

    @router.get(
        "/v1/net-worth", response_model=NetWorthHistory, response_model_exclude_unset=True, dependencies=spend_access
    )
    async def get_net_worth(reader: SpendReader, response: Response) -> NetWorthHistory:
        response.headers["Cache-Control"] = "no-store"
        return await reader.read_net_worth()

    @router.get("/v1/sustainability", response_model=SustainabilityView, dependencies=spend_access)
    async def get_sustainability(
        reader: SpendReader, window_days: Annotated[int | None, Query(ge=1, le=730)] = None
    ) -> SustainabilityView:
        try:
            return await reader.read_sustainability(window_days)
        except ValueError as error:
            raise HTTPException(status_code=422, detail="Window is not configured for sustainability.") from error

    @router.get("/v1/sustainability/windows", response_model=SustainabilityDashboard, dependencies=spend_access)
    async def get_sustainability_dashboard(reader: SpendReader) -> SustainabilityDashboard:
        return await reader.read_sustainability_dashboard()

    @router.get("/v2/events", dependencies=summary_access)
    async def events(
        request: Request, reader: SpendReader, estimate_period_id: EstimatePeriodId | None = None
    ) -> StreamingResponse:
        return StreamingResponse(
            _event_stream(request, reader, estimate_period_id),
            media_type="text/event-stream",
            headers={"Cache-Control": "no-cache, no-transform", "Connection": "keep-alive", "X-Accel-Buffering": "no"},
        )

    return router


async def _event_stream(
    request: Request, service: SpendService, estimate_period_id: EstimatePeriodId | None = None
) -> AsyncGenerator[str]:
    queue = service.subscribe()
    initial_sent = False
    last_report_day = None
    try:
        while not await request.is_disconnected():
            if initial_sent or not service.listening.is_set():
                try:
                    await asyncio.wait_for(queue.get(), timeout=15)
                except TimeoutError:
                    if not service.listening.is_set() or last_report_day == service.report_day(datetime.now(UTC)):
                        yield ": keepalive\n\n"
                        continue

            if not service.listening.is_set():
                continue
            revision = service.revision
            view = await service.read_view(estimate_period_id=estimate_period_id)
            if service.listening.is_set() and service.revision == revision:
                initial_sent = True
                last_report_day = service.report_day(view.generated_at)
                yield _sse_view(view)
    finally:
        service.unsubscribe(queue)


def _sse_view(view: SpendView) -> str:
    data = json.dumps(view.model_dump(mode="json"), separators=(",", ":"), ensure_ascii=False)
    return f"event: view\ndata: {data}\n\n"
