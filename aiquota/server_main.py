"""Build the quota polling and HTTP routes from deployment settings."""

from collections.abc import Awaitable, Callable
from datetime import timedelta

from fastapi import APIRouter, Request

from aiquota.api import (
    BackgroundCollector,
    CollectorMetrics,
    HistoryCollector,
    QuotaAPIService,
    SnapshotFeed,
    create_router,
)
from aiquota.clickhouse import ClickHouseSnapshotSink
from aiquota.config import load as load_config
from aiquota.settings import Settings


def quota_routes(settings: Settings, authorize: Callable[[Request], Awaitable[None]]) -> APIRouter:
    config = load_config(settings.config_path)
    polling = config.polling
    service = QuotaAPIService(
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
