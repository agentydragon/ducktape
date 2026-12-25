"""Dashboard quota routes, collection lifecycle, and source health."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager, suppress
from datetime import timedelta

import anyio
import httpx
from fastapi import APIRouter, Depends, FastAPI, HTTPException, Request, Response
from fastapi.responses import JSONResponse, PlainTextResponse, StreamingResponse
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest

from dashboard.aiquota.clickhouse import ClickHouseSnapshotSink
from dashboard.aiquota.collector import (
    BackgroundCollector,
    CollectorMetrics,
    HistoryCollector,
    QuotaService,
    SnapshotFeed,
)
from dashboard.aiquota.config import load
from dashboard.aiquota.models import FetchSuccess, QuotaSnapshot, account_capture_key
from dashboard.aiquota.render.view_model import AllQuotasView, to_view
from dashboard.health import Freshness, HealthStatus, SourceHealth
from dashboard.server.settings import QuotaSettings


def quota_routes(settings: QuotaSettings, authorize: Callable[[Request], Awaitable[None]]) -> APIRouter:
    config = load(settings.config_path)
    polling = config.polling
    service = QuotaService(
        config,
        cache_ttl=(
            settings.cache_ttl if polling.cache_ttl_seconds is None else timedelta(seconds=polling.cache_ttl_seconds)
        ),
        cli_proxy_api_key=settings.cli_proxy_api_key.get_secret_value() if settings.cli_proxy_api_key else None,
    )
    metrics = CollectorMetrics()
    feed = SnapshotFeed(service)
    sink: ClickHouseSnapshotSink | None = None
    history_collector: HistoryCollector | None = None
    if settings.clickhouse_url:
        assert settings.clickhouse_password is not None
        sink = ClickHouseSnapshotSink(
            url=settings.clickhouse_url,
            username=settings.clickhouse_username,
            password=settings.clickhouse_password.get_secret_value(),
            database=settings.clickhouse_database,
            raw_table=settings.clickhouse_raw_table,
        )
        history_collector = HistoryCollector(
            service,
            sink,
            interval=timedelta(seconds=polling.history_interval_seconds or settings.history_interval_seconds),
            metrics=metrics,
        )
    collector = BackgroundCollector(
        feed,
        sink,
        interval=timedelta(seconds=polling.poll_interval_seconds or settings.poll_interval_seconds),
        metrics=metrics,
    )
    return create_router(
        authorize=authorize,
        feed=feed,
        collector=collector,
        history_collector=history_collector,
        metrics=metrics,
        refresh_on_read=polling.refresh_on_read,
    )


_CACHE_CONTROL = {"Cache-Control": "no-store"}
_VIEW_UPDATE_SECONDS = 1


def _view_event(snapshot: QuotaSnapshot, poll_interval: timedelta | None) -> bytes:
    view = to_view(snapshot.quotas, poll_interval=poll_interval)
    return f"event: view\ndata: {view.model_dump_json()}\n\n".encode()


def _quota_health(
    snapshot: QuotaSnapshot | None,
    *,
    fetch_error: str | None,
    collector_error: str | None,
    poll_interval: timedelta | None,
) -> SourceHealth:
    if snapshot is None:
        detail = (
            f"Quota collection failed ({fetch_error or collector_error})."
            if fetch_error is not None or collector_error is not None
            else "Waiting for the first quota reading."
        )
        return SourceHealth(
            source="quota",
            status=HealthStatus.UNAVAILABLE,
            detail=detail,
            observed_at=None,
            freshness=Freshness.UNKNOWN,
            waiting=fetch_error is None and collector_error is None,
        )

    providers = to_view(snapshot.quotas, poll_interval=poll_interval).providers
    if not providers:
        return SourceHealth(
            source="quota",
            status=HealthStatus.UNAVAILABLE,
            detail="No quota providers are configured.",
            observed_at=None,
            freshness=Freshness.UNKNOWN,
        )

    observed = [provider.display.observed_at for provider in providers if provider.display.observed_at is not None]
    stale = any(provider.stale_since is not None for provider in providers)
    unknown = len(observed) != len(providers)
    fresh = sum(isinstance(provider.last_output.result, FetchSuccess) for provider in providers)
    provider_failure = fresh != len(providers)
    partial_balance_failure = any(balance.error is not None for provider in providers for balance in provider.balances)
    observed_at = min(observed, default=None)
    freshness = Freshness.STALE if stale else Freshness.UNKNOWN if unknown else Freshness.CURRENT

    if fresh == 0 and unknown:
        status = HealthStatus.UNAVAILABLE
    elif stale or provider_failure or partial_balance_failure or fetch_error is not None or collector_error is not None:
        status = HealthStatus.DEGRADED
    else:
        status = HealthStatus.HEALTHY

    if collector_error is not None:
        detail = f"Quota collection failed ({collector_error})."
    elif fetch_error is not None:
        detail = f"Quota refresh failed ({fetch_error})."
    elif stale:
        detail = "One or more quota readings passed their freshness deadline."
    elif partial_balance_failure:
        detail = "A quota provider returned partial billing data."
    elif provider_failure:
        detail = "One or more quota provider refreshes failed."
    else:
        detail = ""

    return SourceHealth(source="quota", status=status, detail=detail, observed_at=observed_at, freshness=freshness)


def create_router(
    authorize: Callable[[Request], Awaitable[None]],
    *,
    feed: SnapshotFeed,
    collector: BackgroundCollector | None = None,
    history_collector: HistoryCollector | None = None,
    metrics: CollectorMetrics | None = None,
    refresh_on_read: bool = True,
) -> APIRouter:
    app_metrics = metrics or (collector.metrics if collector else CollectorMetrics())
    poll_interval = collector.interval if collector is not None else None
    if collector is not None:
        collector.bind_fetcher(feed)

    @asynccontextmanager
    async def lifespan(_: FastAPI) -> AsyncIterator[None]:
        async with anyio.create_task_group() as tasks:
            tasks.start_soon(feed.run_time_transitions, name="aiquota-view-transitions")
            if collector is not None:
                tasks.start_soon(collector.run, name="aiquota-clickhouse-collector")
            if history_collector is not None:
                tasks.start_soon(history_collector.run, name="aiquota-history-collector")
            try:
                yield
            finally:
                tasks.cancel_scope.cancel()

    router = APIRouter(lifespan=lifespan)

    async def read_snapshot() -> QuotaSnapshot:
        if refresh_on_read:
            return await feed.fetch()
        snapshot = feed.latest
        if snapshot is None:
            raise HTTPException(status_code=503, detail="waiting for the first quota poll", headers=_CACHE_CONTROL)
        return snapshot

    @router.get("/readyz/quota", include_in_schema=False)
    async def readyz() -> JSONResponse:
        if not all(runner is None or runner.is_running for runner in (collector, history_collector)):
            return JSONResponse({"status": "unavailable"}, status_code=503)
        if collector is None or not collector.requires_persistence_for_readiness:
            return JSONResponse({"status": "ready"})
        if collector.has_persisted:
            return JSONResponse({"status": "ready"})
        return JSONResponse({"status": "collecting"}, status_code=503)

    @router.get("/metrics", include_in_schema=False)
    async def prometheus_metrics() -> PlainTextResponse:
        return PlainTextResponse(generate_latest(app_metrics.registry).decode(), media_type=CONTENT_TYPE_LATEST)

    @router.get("/api/quota/v1/quotas", dependencies=[Depends(authorize)])
    async def quotas(response: Response) -> AllQuotasView:
        snapshot = await read_snapshot()
        response.headers.update(_CACHE_CONTROL)
        return to_view(snapshot.quotas, poll_interval=poll_interval)

    @router.get("/api/quota/v1/events", dependencies=[Depends(authorize)])
    async def events(request: Request) -> StreamingResponse:
        if not refresh_on_read and feed.latest is None and (collector is None or not collector.is_running):
            raise HTTPException(status_code=503, detail="waiting for the first quota poll", headers=_CACHE_CONTROL)
        if refresh_on_read and feed.latest is None:
            # Feed state carries the failure for the health event; keep SSE open
            # so background collection or another successful read can recover it.
            with suppress(httpx.HTTPError, OSError, TimeoutError):
                await feed.fetch()

        async def event_stream() -> AsyncIterator[bytes]:
            subscription = await feed.subscribe_current()
            revision = subscription.revision
            view_revision = subscription.view_revision
            snapshot = subscription.snapshot
            last_health = _quota_health(
                snapshot,
                fetch_error=feed.last_fetch_error,
                collector_error=collector.last_error if collector is not None else None,
                poll_interval=poll_interval,
            )
            try:
                if snapshot is None:
                    yield last_health.sse()
                else:
                    yield _view_event(snapshot, poll_interval)
                    yield last_health.sse()
                while True:
                    if await request.is_disconnected():
                        return
                    published_view = False
                    try:
                        revision, next_view_revision, next_snapshot = await asyncio.wait_for(
                            feed.wait_for_change(revision), timeout=_VIEW_UPDATE_SECONDS
                        )
                    except TimeoutError:
                        if await request.is_disconnected():
                            return
                        next_view_revision = view_revision
                        next_snapshot = snapshot
                        if snapshot is None:
                            yield b": keepalive\n\n"
                        else:
                            yield _view_event(snapshot, poll_interval)
                            published_view = True
                    else:
                        if next_view_revision != view_revision and next_snapshot is not None:
                            snapshot = next_snapshot
                            view_revision = next_view_revision
                            yield _view_event(snapshot, poll_interval)
                            published_view = True
                    health = _quota_health(
                        snapshot,
                        fetch_error=feed.last_fetch_error,
                        collector_error=collector.last_error if collector is not None else None,
                        poll_interval=poll_interval,
                    )
                    if health != last_health:
                        # A healthy state is evidence of a successful source
                        # read. Include the view first even if a persistence-only
                        # collector transition reused an equal snapshot.
                        if health.status is HealthStatus.HEALTHY and not published_view:
                            assert snapshot is not None
                            yield _view_event(snapshot, poll_interval)
                        yield health.sse()
                        last_health = health
            finally:
                await feed.close_subscription(subscription.token)

        return StreamingResponse(
            event_stream(), media_type="text/event-stream", headers={**_CACHE_CONTROL, "X-Accel-Buffering": "no"}
        )

    @router.get("/api/quota/v1/providers/{provider}/raw", dependencies=[Depends(authorize)])
    async def provider_raw(provider: str, account_id: str | None = None) -> JSONResponse:
        snapshot = await read_snapshot()
        selected = select_account(provider, account_id, snapshot)
        return raw_response(provider, account_capture_key(provider, selected), snapshot)

    @router.get("/api/quota/v1/providers/{provider}/prepaid-balance/raw", dependencies=[Depends(authorize)])
    async def provider_prepaid_balance_raw(provider: str, account_id: str | None = None) -> JSONResponse:
        snapshot = await read_snapshot()
        if provider not in {quota.provider for quota in snapshot.quotas.providers}:
            raise HTTPException(status_code=404, detail="unknown provider", headers=_CACHE_CONTROL)
        if provider != "claude":
            raise HTTPException(status_code=404, detail="unknown provider endpoint", headers=_CACHE_CONTROL)
        selected = select_account(provider, account_id, snapshot)
        return raw_response(provider, account_capture_key("claude_prepaid_balance", selected), snapshot)

    def select_account(provider: str, account_id: str | None, snapshot: QuotaSnapshot) -> str | None:
        matching = [q for q in snapshot.quotas.providers if q.provider == provider]
        if account_id is not None:
            matching = [q for q in matching if q.account_id == account_id]
        if not matching:
            raise HTTPException(status_code=404, detail="unknown provider account", headers=_CACHE_CONTROL)
        if len(matching) != 1:
            raise HTTPException(status_code=400, detail="account_id is required", headers=_CACHE_CONTROL)
        return matching[0].account_id

    def raw_response(provider: str, capture_key: str, snapshot: QuotaSnapshot) -> JSONResponse:
        raw = snapshot.raw_responses.get(capture_key)
        if raw is None:
            raise HTTPException(status_code=503, detail="no upstream response available", headers=_CACHE_CONTROL)
        return JSONResponse(
            {
                "provider": provider,
                "fetched_at": snapshot.quotas.fetched_at.isoformat(),
                "upstream": raw.model_dump(mode="json"),
            },
            headers=_CACHE_CONTROL,
        )

    return router
