"""Quota HTTP routes and background collection for the provider adapters.

Provider responses are cached in process memory; the optional ClickHouse sink
appends each snapshot to analytics storage. With `cli_proxy_api.url` set (the
deployed configuration) the Claude and Codex adapters reach their providers
through CLIProxyAPI, which owns credential refresh, so this process never reads
or writes credential files.
"""

from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import logging
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager, suppress
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from typing import Protocol

import anyio
import httpx
from fastapi import APIRouter, Depends, FastAPI, HTTPException, Request, Response
from fastapi.responses import JSONResponse, PlainTextResponse, StreamingResponse
from prometheus_client import CONTENT_TYPE_LATEST, CollectorRegistry, Counter, Gauge, generate_latest

from aiquota.cache import _instantiate_accounts, poll_quotas
from aiquota.config import Config
from aiquota.models import (
    FetchSuccess,
    HistoryObservation,
    HistorySnapshot,
    QuotaSnapshot,
    RawUpstreamResponse,
    account_capture_key,
)
from aiquota.providers.base import SupportsHistory
from aiquota.render.view_model import AllQuotasView, to_view
from dashboard.health import Freshness, HealthStatus, SourceHealth

_CACHE_CONTROL = {"Cache-Control": "no-store"}
_MAX_CAPTURE_BYTES = 1024 * 1024
logger = logging.getLogger(__name__)

_VIEW_UPDATE_SECONDS = 1


class SnapshotFetcher(Protocol):
    async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot: ...


class SnapshotSink(Protocol):
    async def write(self, snapshot: QuotaSnapshot) -> int: ...


class HistoryFetcher(Protocol):
    async def fetch_history(self) -> HistorySnapshot: ...


class HistorySink(Protocol):
    async def write_history(self, snapshot: HistorySnapshot) -> int: ...


@dataclass(frozen=True)
class SnapshotSubscription:
    token: int
    revision: int
    view_revision: int
    snapshot: QuotaSnapshot | None


class SnapshotFeed:
    """One shared latest-snapshot feed for HTTP reads and event-stream clients.

    Updates are kept as a single current value. Subscribers wait on a revision
    predicate, so a slow client skips intermediate snapshots instead of
    accumulating an unbounded queue.
    """

    def __init__(self, fetcher: SnapshotFetcher) -> None:
        self._fetcher = fetcher
        self._condition = asyncio.Condition()
        self._fetch_lock = asyncio.Lock()
        self._snapshot: QuotaSnapshot | None = None
        self._revision = 0
        self._view_revision = 0
        self._fetch_revision = 0
        self._last_fetch_error: str | None = None
        self._next_subscriber = 0
        self._subscribers: set[int] = set()

    @property
    def latest(self) -> QuotaSnapshot | None:
        return self._snapshot

    @property
    def last_fetch_error(self) -> str | None:
        return self._last_fetch_error

    async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
        # Non-forced calls let the source's cache decide whether to poll providers.
        # Calls that were already waiting when a refresh began share its result,
        # including forced collector calls. A later forced call starts a new
        # provider poll as requested.
        observed_fetch_revision = self._fetch_revision
        async with self._fetch_lock:
            if self._fetch_revision != observed_fetch_revision and self._snapshot is not None:
                return self._snapshot
            try:
                snapshot = await self._fetcher.fetch(force_refresh=force_refresh)
            except (httpx.HTTPError, OSError, TimeoutError) as error:
                self._last_fetch_error = type(error).__name__
                await self.signal()
                raise
            self._fetch_revision += 1
            had_fetch_error = self._last_fetch_error is not None
            had_same_snapshot = self._snapshot == snapshot
            self._last_fetch_error = None
            await self.publish(snapshot)
            if had_fetch_error and had_same_snapshot:
                await self.signal()
            return snapshot

    async def publish(self, snapshot: QuotaSnapshot) -> int:
        async with self._condition:
            if self._snapshot == snapshot:
                return self._revision
            self._snapshot = snapshot
            self._revision += 1
            self._view_revision += 1
            self._condition.notify_all()
            return self._revision

    async def publish_time_transition(self, snapshot: QuotaSnapshot, expected_revision: int) -> None:
        async with self._condition:
            if self._revision != expected_revision or self._snapshot is not snapshot:
                return
            self._revision += 1
            self._view_revision += 1
            self._condition.notify_all()

    async def signal(self) -> None:
        """Wake subscribers for a health-only transition without a new view."""
        async with self._condition:
            self._revision += 1
            self._condition.notify_all()

    async def subscribe_current(self) -> SnapshotSubscription:
        async with self._condition:
            self._next_subscriber += 1
            token = self._next_subscriber
            self._subscribers.add(token)
            self._condition.notify_all()
            return SnapshotSubscription(token, self._revision, self._view_revision, self._snapshot)

    async def open_subscription(self) -> SnapshotSubscription:
        await self.fetch()
        return await self.subscribe_current()

    async def close_subscription(self, token: int) -> None:
        async with self._condition:
            self._subscribers.discard(token)
            self._condition.notify_all()

    async def wait_for_subscribers(self, count: int) -> None:
        async with self._condition:
            await self._condition.wait_for(lambda: len(self._subscribers) == count)

    async def wait_after(self, revision: int) -> tuple[int, QuotaSnapshot]:
        async with self._condition:
            await self._condition.wait_for(lambda: self._revision > revision)
            assert self._snapshot is not None
            return self._revision, self._snapshot

    async def wait_for_change(self, revision: int) -> tuple[int, int, QuotaSnapshot | None]:
        async with self._condition:
            await self._condition.wait_for(lambda: self._revision > revision)
            return self._revision, self._view_revision, self._snapshot

    async def _wait_for_snapshot(self) -> tuple[int, QuotaSnapshot]:
        async with self._condition:
            await self._condition.wait_for(lambda: self._snapshot is not None)
            assert self._snapshot is not None
            return self._revision, self._snapshot

    async def run_time_transitions(self) -> None:
        """Republish when a view's time-derived peak-burn status changes."""
        while True:
            revision, snapshot = await self._wait_for_snapshot()
            transition = _next_view_transition(snapshot)
            if transition is None:
                await self.wait_after(revision)
                continue
            delay = max(0.0, (transition - datetime.now(UTC)).total_seconds())
            try:
                await asyncio.wait_for(self.wait_after(revision), timeout=delay)
            except TimeoutError:
                # A new revision is useful even though the provider snapshot is
                # unchanged: clients must recompute its time-derived view now.
                # The revision guard prevents a timer from replacing a newer
                # provider snapshot that arrived as its timeout expired.
                await self.publish_time_transition(snapshot, revision)


def _next_view_transition(snapshot: QuotaSnapshot) -> datetime | None:
    now = datetime.now(UTC)
    providers = to_view(snapshot.quotas, now).providers
    changes = [provider.burn.changes_at for provider in providers if provider.burn is not None]
    for provider in providers:
        result = provider.display.result
        if result is None:
            continue
        for grant in result.claude_reset_grants or []:
            changes.extend(
                transition
                for transition in (grant.starts_at, grant.expires_at)
                if transition is not None and transition > now
            )
    return min(changes) if changes else None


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


class CollectorMetrics:
    def __init__(self, registry: CollectorRegistry | None = None) -> None:
        self.registry = registry or CollectorRegistry()
        self.polls = Counter(
            "aiquota_poll_total", "Background quota collection attempts", ["result"], registry=self.registry
        )
        self.provider_success = Gauge(
            "aiquota_provider_scrape_success",
            "Whether every latest account fetch for the provider succeeded",
            ["provider"],
            registry=self.registry,
        )
        self.last_success = Gauge(
            "aiquota_last_persisted_timestamp_seconds",
            "Unix timestamp of the latest snapshot persisted to ClickHouse",
            registry=self.registry,
        )
        self.clickhouse_writes = Counter(
            "aiquota_clickhouse_write_total", "ClickHouse batch writes", ["result"], registry=self.registry
        )
        self.clickhouse_rows = Counter(
            "aiquota_clickhouse_rows_total", "Rows appended to ClickHouse", registry=self.registry
        )
        self.history_polls = Counter(
            "aiquota_history_poll_total", "Provider history collection attempts", ["result"], registry=self.registry
        )
        self.history_rows = Counter(
            "aiquota_history_rows_total", "History observations appended to ClickHouse", registry=self.registry
        )
        self.ready = Gauge(
            "aiquota_collector_ready",
            "Whether at least one snapshot has been persisted to ClickHouse",
            registry=self.registry,
        )


class BackgroundCollector:
    """Continuously refresh providers and optionally append snapshots to a sink."""

    def __init__(
        self, fetcher: SnapshotFetcher, sink: SnapshotSink | None, *, interval: timedelta, metrics: CollectorMetrics
    ) -> None:
        self._fetcher = fetcher
        self._sink = sink
        self.interval = interval
        self.metrics = metrics
        self.has_persisted = False
        self.is_running = False
        self._has_collected = False
        self.last_error: str | None = None
        self._feed: SnapshotFeed | None = fetcher if isinstance(fetcher, SnapshotFeed) else None

    @property
    def requires_persistence_for_readiness(self) -> bool:
        return self._sink is not None

    def bind_fetcher(self, fetcher: SnapshotFetcher) -> None:
        """Use the app's publication feed for collector snapshots as well."""
        self._fetcher = fetcher
        self._feed = fetcher if isinstance(fetcher, SnapshotFeed) else None

    async def run(self) -> None:
        self.is_running = True
        try:
            while True:
                await self.poll_once()
                await asyncio.sleep(self.interval.total_seconds())
        finally:
            self.is_running = False

    async def poll_once(self) -> None:
        try:
            # The first poll joins a simultaneous lazy GET/SSE seed fetch. Later
            # polls preserve the configured unconditional refresh cadence.
            snapshot = await self._fetcher.fetch(force_refresh=self._has_collected)
            self._has_collected = True
        except (httpx.HTTPError, OSError, TimeoutError) as error:
            self.last_error = type(error).__name__
            if self._feed is not None:
                await self._feed.signal()
            self.metrics.polls.labels(result="error").inc()
            logger.exception("aiquota quota fetch failed")
            return
        self.metrics.provider_success.clear()
        for name in {provider.provider for provider in snapshot.quotas.providers}:
            self.metrics.provider_success.labels(provider=name).set(
                int(
                    all(
                        isinstance(p.last_output.result, FetchSuccess)
                        for p in snapshot.quotas.providers
                        if p.provider == name
                    )
                )
            )
        if self._sink is None:
            recovered = self.last_error is not None
            self.last_error = None
            self.metrics.polls.labels(result="success").inc()
            if recovered and self._feed is not None:
                await self._feed.signal()
            return
        try:
            rows = await self._sink.write(snapshot)
        except (httpx.HTTPError, OSError, TimeoutError) as error:
            self.last_error = type(error).__name__
            if self._feed is not None:
                await self._feed.signal()
            self.metrics.polls.labels(result="error").inc()
            self.metrics.clickhouse_writes.labels(result="error").inc()
            logger.exception("aiquota ClickHouse write failed")
            return
        recovered = self.last_error is not None
        self.last_error = None
        self.metrics.polls.labels(result="success").inc()
        self.metrics.clickhouse_writes.labels(result="success").inc()
        self.metrics.clickhouse_rows.inc(rows)
        self.metrics.last_success.set(datetime.now(UTC).timestamp())
        if recovered and self._feed is not None:
            await self._feed.signal()
        self.metrics.ready.set(1)
        self.has_persisted = True


class HistoryCollector:
    """Poll the provider history endpoints on their own, slower schedule.

    Kept apart from the quota collector because these endpoints restate months
    of unchanged history on every call: polling them at the quota cadence would
    rewrite a whole year every five minutes for no new information.
    """

    def __init__(
        self, fetcher: HistoryFetcher, sink: HistorySink, *, interval: timedelta, metrics: CollectorMetrics
    ) -> None:
        self._fetcher = fetcher
        self._sink = sink
        self._interval = interval
        self.metrics = metrics
        self.is_running = False

    async def run(self) -> None:
        self.is_running = True
        try:
            while True:
                await self.poll_once()
                await asyncio.sleep(self._interval.total_seconds())
        finally:
            self.is_running = False

    async def poll_once(self) -> None:
        try:
            snapshot = await self._fetcher.fetch_history()
            rows = await self._sink.write_history(snapshot)
        except httpx.HTTPError, OSError:
            self.metrics.history_polls.labels(result="error").inc()
            logger.exception("aiquota history collection failed")
            return
        self.metrics.history_polls.labels(result="partial" if snapshot.errors else "success").inc()
        self.metrics.history_rows.inc(rows)


class _CapturingClientFactory:
    """Provider HTTP client factory which captures only the declared endpoint bodies."""

    def __init__(self, *, transport: httpx.AsyncBaseTransport | None = None) -> None:
        self._transport = transport
        self.responses: dict[str, RawUpstreamResponse] = {}

    def __call__(self, capture_key: str, response_urls: set[str], timeout: float) -> httpx.AsyncClient:
        async def capture(response: httpx.Response) -> None:
            if str(response.request.url) not in response_urls:
                return
            content = await response.aread()
            status_code = response.status_code
            content_type = response.headers.get("Content-Type")
            if str(response.request.url).endswith("/api-call"):
                try:
                    envelope = json.loads(content)
                    if isinstance(envelope, dict) and isinstance(envelope.get("status_code"), int):
                        status_code = envelope["status_code"]
                        inner_body = envelope.get("body", "")
                        if isinstance(inner_body, str):
                            content = inner_body.encode()
                        inner_headers = envelope.get("header")
                        if isinstance(inner_headers, dict):
                            raw_content_type = inner_headers.get("Content-Type") or inner_headers.get("content-type")
                            if isinstance(raw_content_type, list) and raw_content_type:
                                raw_content_type = raw_content_type[0]
                            if isinstance(raw_content_type, str):
                                content_type = raw_content_type
                except TypeError, ValueError, json.JSONDecodeError:
                    pass
            truncated = len(content) > _MAX_CAPTURE_BYTES
            captured = content[:_MAX_CAPTURE_BYTES]
            try:
                body: object = json.loads(captured)
            except json.JSONDecodeError, UnicodeDecodeError:
                body = captured.decode("utf-8", errors="replace")
            self.responses[capture_key] = RawUpstreamResponse(
                status_code=status_code,
                content_type=content_type,
                body=body,
                body_base64=base64.b64encode(captured).decode(),
                body_sha256=hashlib.sha256(content).hexdigest(),
                body_size_bytes=len(content),
                truncated=truncated,
            )

        kwargs: dict[str, object] = {
            "timeout": timeout,
            "event_hooks": {"response": [capture]},
            # Do not inherit a pod-wide HTTPS_PROXY: CLIProxyAPI management
            # calls must go directly to the in-cluster service.
            "trust_env": False,
        }
        if self._transport is not None:
            kwargs["transport"] = self._transport
        return httpx.AsyncClient(**kwargs)  # type: ignore[arg-type]


class QuotaAPIService:
    """In-memory, coalesced quota collector with no disk-backed cache."""

    def __init__(
        self, config: Config, *, cache_ttl: timedelta = timedelta(seconds=120), cli_proxy_api_key: str | None = None
    ) -> None:
        self._config = config
        self._cache_ttl = cache_ttl
        self._cli_proxy_api_key = cli_proxy_api_key
        self._snapshot: QuotaSnapshot | None = None
        self._lock = asyncio.Lock()

    async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
        if not force_refresh and self._is_fresh(self._snapshot):
            assert self._snapshot is not None
            return self._snapshot
        async with self._lock:
            if not force_refresh and self._is_fresh(self._snapshot):
                assert self._snapshot is not None
                return self._snapshot
            factory = _CapturingClientFactory()
            providers = await _instantiate_accounts(self._config, factory, self._cli_proxy_api_key)
            quotas = await poll_quotas(providers, self._snapshot.quotas if self._snapshot else None)
            self._snapshot = QuotaSnapshot(quotas=quotas, raw_responses=factory.responses)
            return self._snapshot

    async def fetch_history(self) -> HistorySnapshot:
        """Read every enabled provider's history endpoints once.

        Deliberately outside the quota cache and its lock: history collection
        runs on its own schedule and must not make a `/api/quota/v1/quotas` caller wait.
        """

        factory = _CapturingClientFactory()
        providers = await _instantiate_accounts(self._config, factory, self._cli_proxy_api_key)
        history_providers = [provider for provider in providers if isinstance(provider, SupportsHistory)]
        batches = await asyncio.gather(
            *(provider.fetch_history() for provider in history_providers), return_exceptions=True
        )
        observations: list[HistoryObservation] = []
        errors = [
            f"{provider.name}: account discovery failed"
            for provider in providers
            if provider.name == "codex" and not isinstance(provider, SupportsHistory)
        ]
        for provider, batch in zip(history_providers, batches, strict=True):
            if isinstance(batch, BaseException):
                logger.warning("%s history fetch failed: %s", provider.name, type(batch).__name__)
                errors.append(f"{provider.name}: {type(batch).__name__}")
                continue
            observations.extend(
                observation.model_copy(update={"account_id": provider.account_id}) for observation in batch
            )
            errors.extend(getattr(provider, "history_errors", []))
        return HistorySnapshot(
            observations=observations, fetched_at=datetime.now(UTC), raw_responses=factory.responses, errors=errors
        )

    def _is_fresh(self, snapshot: QuotaSnapshot | None) -> bool:
        return snapshot is not None and datetime.now(UTC) - snapshot.quotas.fetched_at < self._cache_ttl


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
