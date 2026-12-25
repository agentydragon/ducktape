"""Spending HTTP routes and the PostgreSQL view event stream."""

from __future__ import annotations

import asyncio
import json
import logging
from collections.abc import AsyncGenerator, Awaitable, Callable
from datetime import UTC, datetime
from typing import Annotated, cast

from fastapi import APIRouter, Depends, HTTPException, Query, Request
from fastapi.responses import Response, StreamingResponse
from sqlalchemy.exc import SQLAlchemyError

from dashboard.health import Freshness, HealthStatus, SourceHealth
from finance.plaid.spend.allowance import EstimatePeriodId, PeriodId, TransactionPeriodId
from finance.plaid.spend.models import (
    CompleteSpending,
    PartialSpending,
    SpendConfigurationView,
    SpendTransactionsView,
    SpendView,
    TransactionCoverageReason,
    UnavailableCardPeriod,
    UnavailableSpending,
)
from finance.plaid.spend.net_worth import NetWorthHistory
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.sustainability import SustainabilityDashboard, SustainabilityView

logger = logging.getLogger(__name__)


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
    view: SpendView | None = None
    last_read_error: str | None = None
    last_health: SourceHealth | None = None
    try:
        if not service.listening.is_set():
            last_health = _spend_health(view, service)
            yield last_health.sse().decode()
        while not await request.is_disconnected():
            if view is not None or last_read_error is not None or not service.listening.is_set():
                try:
                    await asyncio.wait_for(queue.get(), timeout=15)
                except TimeoutError:
                    health = _spend_health(view, service, read_error=last_read_error)
                    if health != last_health:
                        yield health.sse().decode()
                        last_health = health
                    if not service.listening.is_set() or (
                        last_read_error is None
                        and view is not None
                        and not service.view_expired(view, datetime.now(UTC))
                    ):
                        yield ": keepalive\n\n"
                        continue

            if not service.listening.is_set():
                health = _spend_health(view, service, read_error=last_read_error)
                if health != last_health:
                    yield health.sse().decode()
                    last_health = health
                continue
            revision = service.revision
            try:
                refreshed_view = await service.read_view(estimate_period_id=estimate_period_id)
            except SQLAlchemyError as error:
                last_read_error = type(error).__name__
                logger.warning("Could not read the spending source (%s)", type(error).__name__)
                health = _spend_health(view, service, read_error=last_read_error)
                if health != last_health:
                    yield health.sse().decode()
                    last_health = health
                continue
            if (
                isinstance(refreshed_view.spending, UnavailableSpending)
                and refreshed_view.spending.reason == "source_unavailable"
            ):
                last_read_error = "database query failed"
                health = _spend_health(view, service, read_error=last_read_error)
                if health != last_health:
                    yield health.sse().decode()
                    last_health = health
                continue
            if service.listening.is_set() and service.revision == revision:
                view = refreshed_view
                last_read_error = None
                yield _sse_view(refreshed_view)
                health = _spend_health(refreshed_view, service)
                if health != last_health:
                    yield health.sse().decode()
                    last_health = health
    finally:
        service.unsubscribe(queue)


def _spend_health(view: SpendView | None, service: SpendService, *, read_error: str | None = None) -> SourceHealth:
    if view is None:
        failed = service.listener_error or read_error
        return SourceHealth(
            source="spend",
            status=HealthStatus.UNAVAILABLE,
            detail=f"Spending source unavailable ({failed})." if failed is not None else "",
            observed_at=None,
            freshness=Freshness.UNKNOWN,
            waiting=failed is None and not service.listening.is_set(),
        )

    observations = [card.last_synced_at for card in view.cards if card.last_synced_at is not None]
    spending = view.spending
    issues = []
    if isinstance(spending, PartialSpending):
        issues.extend(spending.account_issues)
        observations.extend([spending.recent.last_synced_at] if spending.recent.last_synced_at is not None else [])
    elif isinstance(spending, CompleteSpending):
        observations.extend([spending.recent.last_synced_at] if spending.recent.last_synced_at is not None else [])
    elif isinstance(spending, UnavailableSpending):
        issues.extend(spending.account_issues)

    observed_at = min(observations, default=None)
    stale = any(issue.reason is TransactionCoverageReason.STALE for issue in issues)
    unavailable_data = isinstance(spending, UnavailableSpending)
    incomplete = (
        bool(issues)
        or unavailable_data
        or any(isinstance(card.statement_period, UnavailableCardPeriod) for card in view.cards)
    )

    if not service.listening.is_set():
        return SourceHealth(
            source="spend",
            status=HealthStatus.UNAVAILABLE,
            detail=(
                f"PostgreSQL change listener disconnected ({service.listener_error}); the retained view may have missed changes."
                if service.listener_error is not None
                else "PostgreSQL change listener is disconnected; the retained view may have missed changes."
            ),
            observed_at=observed_at,
            freshness=Freshness.STALE if observed_at is not None else Freshness.UNKNOWN,
        )
    if read_error is not None:
        return SourceHealth(
            source="spend",
            status=HealthStatus.UNAVAILABLE,
            detail=f"Spending source read failed ({read_error}).",
            observed_at=observed_at,
            freshness=Freshness.STALE if observed_at is not None else Freshness.UNKNOWN,
        )
    if isinstance(spending, UnavailableSpending) and spending.reason == "source_unavailable":
        return SourceHealth(
            source="spend",
            status=HealthStatus.UNAVAILABLE,
            detail="The spending database could not provide the view.",
            observed_at=observed_at,
            freshness=Freshness.UNKNOWN,
        )
    if stale:
        detail = "One or more linked Plaid accounts are past the configured sync age."
        freshness = Freshness.STALE
    elif unavailable_data:
        detail = "The allowance has no usable source data."
        freshness = Freshness.UNKNOWN
    elif incomplete:
        detail = "Some linked Plaid account coverage is incomplete."
        freshness = Freshness.UNKNOWN
    elif observed_at is None:
        detail = ""
        freshness = Freshness.UNKNOWN
    else:
        detail = ""
        freshness = Freshness.CURRENT
    return SourceHealth(
        source="spend",
        status=HealthStatus.DEGRADED if incomplete else HealthStatus.HEALTHY,
        detail=detail,
        observed_at=observed_at,
        freshness=freshness,
    )


def _sse_view(view: SpendView) -> str:
    data = json.dumps(view.model_dump(mode="json"), separators=(",", ":"), ensure_ascii=False)
    return f"event: view\ndata: {data}\n\n"
