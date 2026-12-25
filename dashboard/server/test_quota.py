import asyncio
import base64
import json
from collections import Counter
from collections.abc import AsyncGenerator, AsyncIterator, Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path
from uuid import UUID

import httpx
import pytest
import pytest_asyncio
import pytest_bazel
from fastapi import FastAPI, Request
from pydantic import ValidationError

from dashboard.aiquota import collector
from dashboard.aiquota.collector import (
    BackgroundCollector,
    CollectorMetrics,
    QuotaService,
    SnapshotFeed,
    SnapshotFetcher,
    _CapturingClientFactory,
    _next_view_transition,
)
from dashboard.aiquota.config import Config, load
from dashboard.aiquota.models import (
    AllQuotas,
    ClaudeResetGrant,
    FetchError,
    FetchSuccess,
    PrepaidBalanceAvailable,
    ProviderFetch,
    ProviderQuota,
    QuotaSnapshot,
    QuotaWindow,
    RawUpstreamResponse,
)
from dashboard.aiquota.polling import _instantiate, poll_quotas
from dashboard.aiquota.providers.claude import PROFILE_URL, USAGE_URL
from dashboard.aiquota.providers.codex import USAGE_URL as CODEX_USAGE_URL
from dashboard.aiquota.render.view_model import AllQuotasView, refresh_view
from dashboard.health import HealthStatus, SourceHealth
from dashboard.server import quota
from dashboard.server.quota import create_router
from dashboard.server.settings import QuotaSettings
from testing.asgi import serve_app_in_loop

if __name__ == "__main__":
    pytest_bazel.main()


class FakeFetcher:
    def __init__(self) -> None:
        now = datetime.now(UTC)
        self.calls = 0
        self.snapshot = QuotaSnapshot(
            quotas=AllQuotas(
                fetched_at=now,
                providers=[
                    ProviderQuota(
                        provider="claude",
                        last_output=ProviderFetch(
                            fetched_at=now,
                            result=FetchSuccess(
                                windows=[QuotaWindow(used_percent=45.0, reset_seconds=3600, window_seconds=5 * 3600)]
                            ),
                        ),
                    )
                ],
            ),
            raw_responses={
                "claude": RawUpstreamResponse(
                    status_code=200,
                    content_type="application/json",
                    body={"five_hour": {"utilization": 45.0, "internal_detail": "upstream-only"}},
                ),
                "claude_prepaid_balance": RawUpstreamResponse(
                    status_code=200,
                    content_type="application/json",
                    body={"balance": {"credits": {"amount_minor": 12345, "exponent": 2}}, "currency": "USD"},
                ),
            },
        )

    async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
        self.calls += 1
        return self.snapshot


def test_empty_success_is_not_a_current_reading() -> None:
    snapshot = FakeFetcher().snapshot
    snapshot.quotas.providers[0].last_output.result = FetchSuccess()
    health = quota._quota_health(snapshot, fetch_error=None, collector_error=None, poll_interval=None)
    assert health.status is HealthStatus.UNAVAILABLE
    assert health.observed_at is None


async def test_openai_platform_accounts_keep_balances_and_raw_responses_separate(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("AIQUOTA_OPENAI_PLATFORM_TOKEN", "read-token")
    config = Config.model_validate(
        {
            "claude": {"enabled": False},
            "codex": {"enabled": False},
            "zai": {"enabled": False},
            "openai_platform": {
                "enabled": True,
                "accounts": {
                    "main": {"url": "https://proxy.example/proxy/main", "label": "Main"},
                    "alt": {"url": "https://proxy.example/proxy/alt", "label": "Alt"},
                },
            },
        }
    )
    fail_alt = False

    def response(request: httpx.Request) -> httpx.Response:
        alt = "/alt/" in request.url.path
        if alt and fail_alt:
            return httpx.Response(503)
        amount = 20 if alt else 10
        return httpx.Response(
            200, json={"total_available": amount, "total_paid_available": amount, "grants": {"data": []}}
        )

    factory = _CapturingClientFactory(transport=httpx.MockTransport(response))
    providers = _instantiate(config, factory)
    first = await poll_quotas(providers, None)
    assert [(p.account_id, p.account_label) for p in first.providers] == [("main", "Main"), ("alt", "Alt")]
    assert [
        p.last_output.result.openai_platform_credits.total_available_usd
        for p in first.providers
        if isinstance(p.last_output.result, FetchSuccess) and p.last_output.result.openai_platform_credits
    ] == [10, 20]
    assert factory.responses["openai_platform:main"].body == {
        "total_available": 10,
        "total_paid_available": 10,
        "grants": {"data": []},
    }
    assert factory.responses["openai_platform:alt"].body == {
        "total_available": 20,
        "total_paid_available": 20,
        "grants": {"data": []},
    }

    fail_alt = True
    second = await poll_quotas(providers, first)
    assert isinstance(second.providers[0].last_output.result, FetchSuccess)
    assert isinstance(second.providers[1].last_output.result, FetchError)
    assert second.providers[1].last_success == first.providers[1].last_success


@pytest.mark.parametrize(
    "settings",
    [
        {"url": "https://proxy.example/main", "accounts": {"alt": {"url": "https://proxy.example/alt"}}},
        {"accounts": {"": {"url": "https://proxy.example/alt"}}},
        {"accounts": {"a": {"url": "https://proxy.example/a"}, "b": {"url": "https://proxy.example/a/"}}},
    ],
)
def test_openai_platform_account_config_rejects_ambiguous_bindings(settings: dict) -> None:
    with pytest.raises(ValidationError):
        Config.model_validate({"openai_platform": settings})


def test_reset_grant_expiry_schedules_view_refresh() -> None:
    now = datetime.now(UTC)
    expiry = now + timedelta(minutes=1)
    result = FetchSuccess(
        claude_reset_grants=[ClaudeResetGrant(label="Fable resets", remaining=1, original=1, expires_at=expiry)]
    )
    quotas = AllQuotas(
        fetched_at=now,
        providers=[ProviderQuota(provider="claude", last_output=ProviderFetch(fetched_at=now, result=result))],
    )
    assert _next_view_transition(QuotaSnapshot(quotas=quotas, raw_responses={})) == expiry


def create_app(
    *, fetcher: SnapshotFetcher, collector: BackgroundCollector | None = None, refresh_on_read: bool = True
) -> FastAPI:
    async def authorize(_request: Request) -> None:
        pass

    feed = fetcher if isinstance(fetcher, SnapshotFeed) else SnapshotFeed(fetcher)
    app = FastAPI()
    app.include_router(
        create_router(authorize=authorize, feed=feed, collector=collector, refresh_on_read=refresh_on_read)
    )
    app.state.snapshot_feed = feed
    return app


@pytest_asyncio.fixture
async def client() -> AsyncGenerator[httpx.AsyncClient]:
    app = create_app(fetcher=FakeFetcher())
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://test") as result:
        yield result


def test_settings_are_loaded_and_validated_from_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AIQUOTA_API_BEARER_TOKEN", "test-bearer")
    monkeypatch.setenv("AIQUOTA_CONFIG", "/tmp/aiquota.toml")
    monkeypatch.setenv("AIQUOTA_CACHE_TTL_SECONDS", "30")
    monkeypatch.setenv("AIQUOTA_CLIPROXY_API_KEY", "management-key")
    monkeypatch.setenv("AIQUOTA_CLICKHOUSE_URL", "http://clickhouse:8123")
    monkeypatch.setenv("AIQUOTA_CLICKHOUSE_PASSWORD", "clickhouse-password")
    monkeypatch.setenv("AIQUOTA_POLL_INTERVAL_SECONDS", "300")

    settings = QuotaSettings()

    assert settings.api_bearer_token.get_secret_value() == "test-bearer"
    assert settings.config_path == Path("/tmp/aiquota.toml")
    assert settings.cache_ttl.total_seconds() == 30
    assert settings.cli_proxy_api_key is not None
    assert settings.cli_proxy_api_key.get_secret_value() == "management-key"
    assert settings.clickhouse_url == "http://clickhouse:8123"
    assert settings.clickhouse_password is not None
    assert settings.clickhouse_password.get_secret_value() == "clickhouse-password"
    assert settings.poll_interval_seconds == 300


async def test_ready_is_public_when_background_collection_is_disabled(client: httpx.AsyncClient) -> None:
    response = await client.get("/readyz/quota")
    assert response.status_code == 200
    assert response.json() == {"status": "ready"}


async def test_metrics_are_public(client: httpx.AsyncClient) -> None:
    response = await client.get("/metrics")
    assert response.status_code == 200
    assert "aiquota_collector_ready" in response.text


async def test_quotas_serve_the_view_model_without_the_raw_payload(client: httpx.AsyncClient) -> None:
    """The browser and the console both need the derived policy bits, not just the raw windows.

    Re-deriving `currently_over_plan` per surface is what drifted before (dashboard/aiquota/AGENTS.md),
    so the endpoint serves the shared view model rather than the bare snapshot.
    """
    response = await client.get("/api/quota/v1/quotas", headers={"Authorization": "Bearer test-bearer"})
    assert response.status_code == 200
    assert response.headers["cache-control"] == "no-store"
    provider = response.json()["providers"][0]
    assert provider["last_output"]["result"]["windows"][0]["used_percent"] == 45.0
    assert provider["currently_over_plan"] is False
    assert provider["extra_status"] == "none"
    assert "internal_detail" not in response.text


async def test_raw_provider_response_is_available_to_authenticated_callers(client: httpx.AsyncClient) -> None:
    response = await client.get("/api/quota/v1/providers/claude/raw", headers={"Authorization": "Bearer test-bearer"})
    assert response.status_code == 200
    assert response.headers["cache-control"] == "no-store"
    assert response.json()["upstream"] == {
        "status_code": 200,
        "content_type": "application/json",
        "body": {"five_hour": {"utilization": 45.0, "internal_detail": "upstream-only"}},
        "body_base64": None,
        "body_sha256": None,
        "body_size_bytes": None,
        "truncated": False,
    }


async def test_prepaid_balance_raw_capture_does_not_replace_claude_usage_raw(client: httpx.AsyncClient) -> None:
    headers = {"Authorization": "Bearer test-bearer"}
    usage_response = await client.get("/api/quota/v1/providers/claude/raw", headers=headers)
    prepaid_response = await client.get("/api/quota/v1/providers/claude/prepaid-balance/raw", headers=headers)

    assert usage_response.status_code == 200
    assert usage_response.json()["upstream"]["body"]["five_hour"]["utilization"] == 45.0
    assert prepaid_response.status_code == 200
    assert prepaid_response.json()["upstream"]["body"]["balance"]["credits"] == {"amount_minor": 12345, "exponent": 2}


def _mock_provider_http(monkeypatch: pytest.MonkeyPatch, handler: Callable[[httpx.Request], httpx.Response]) -> None:
    monkeypatch.setattr(
        collector, "_CapturingClientFactory", lambda: _CapturingClientFactory(transport=httpx.MockTransport(handler))
    )


async def test_real_claude_provider_keeps_usage_and_prepaid_captures_separate(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    org_uuid = "123e4567-e89b-12d3-a456-426614174000"
    balance_url = f"https://api.anthropic.com/api/oauth/organizations/{org_uuid}/prepaid/credits"
    usage_body = {
        "five_hour": {"utilization": 10},
        "cedar_ember": {
            "eligible": True,
            "grants": [{"resets_left": 2, "resets_total": 2, "clears": [], "gives_back_weekly": True}],
        },
    }
    profile_body = {"organization": {"uuid": org_uuid}}
    balance_body = {
        "currency": "USD",
        "balance": {"credits": {"amount_minor": 12345, "exponent": 2}},
        "balance_credits": 123,
        "tranches": [{"remaining_amount_minor_units": 12000}],
    }

    requested_urls: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        requested_urls.append(str(request.url))
        bodies = {
            USAGE_URL: usage_body,
            "https://api.anthropic.com/api/oauth/profile": profile_body,
            balance_url: balance_body,
        }
        return httpx.Response(200, json=bodies[str(request.url)], request=request)

    _mock_provider_http(monkeypatch, handler)
    credentials = tmp_path / "credentials.json"
    credentials.write_text('{"claudeAiOauth": {"accessToken": "placeholder", "expiresAt": 4102444800000}}')
    service = QuotaService(
        Config.model_validate(
            {"claude": {"credentials_path": str(credentials)}, "codex": {"enabled": False}, "zai": {"enabled": False}}
        )
    )

    snapshot = await service.fetch(force_refresh=True)

    assert set(requested_urls) == {USAGE_URL, "https://api.anthropic.com/api/oauth/profile", balance_url}
    assert set(snapshot.raw_responses) == {"claude", "claude_prepaid_balance"}
    assert snapshot.raw_responses["claude"].body == usage_body
    assert snapshot.raw_responses["claude_prepaid_balance"].body == balance_body
    output = snapshot.quotas.providers[0].last_output.result
    assert isinstance(output, FetchSuccess)
    assert output.claude_reset_grants is not None
    assert output.claude_reset_grants[0].remaining == 2
    assert output.claude_reset_grants[0].label == "Fable resets"
    assert output.prepaid_balance is not None
    assert output.prepaid_balance.model_dump() == {
        "kind": "available",
        "amount_minor": 12345,
        "exponent": 2,
        "currency": "USD",
    }


async def test_managed_claude_reuses_each_profiles_organization_for_prepaid_balance(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    profiles = {f"selector-{index}": (str(UUID(int=index)), str(UUID(int=index + 10)), index) for index in (1, 2)}
    requests: Counter[tuple[str, str]] = Counter()

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v0/management/auth-files":
            return httpx.Response(200, json={"files": [{"provider": "claude", "auth_index": key} for key in profiles]})

        assert request.url.path == "/v0/management/api-call"
        payload = json.loads(request.content)
        selector, url = payload["auth_index"], payload["url"]
        requests[selector, url] += 1
        account, organization, amount = profiles[selector]
        bodies = {
            PROFILE_URL: {"account": {"uuid": account}, "organization": {"uuid": organization}},
            USAGE_URL: {"five_hour": {"utilization": amount}},
            f"https://api.anthropic.com/api/oauth/organizations/{organization}/prepaid/credits": {
                "currency": "USD",
                "balance": {"credits": {"amount_minor": amount, "exponent": 2}},
            },
        }
        return httpx.Response(200, json={"status_code": 200, "body": json.dumps(bodies[url])})

    _mock_provider_http(monkeypatch, handler)
    service = QuotaService(
        Config.model_validate(
            {
                "cli_proxy_api": {"url": "http://cliproxy.test/v0/management"},
                "codex": {"enabled": False},
                "zai": {"enabled": False},
            }
        ),
        cli_proxy_api_key="management-key",
    )
    snapshot = await service.fetch(force_refresh=True)

    quotas = {quota.account_id: quota.last_output.result for quota in snapshot.quotas.providers}
    assert set(quotas) == {f"{account}:{organization}" for account, organization, _ in profiles.values()}
    expected_captures = set()
    for selector, (account, organization, amount) in profiles.items():
        account_id = f"{account}:{organization}"
        result = quotas[account_id]
        assert isinstance(result, FetchSuccess)
        assert result.windows[0].used_percent == amount
        assert result.prepaid_balance == PrepaidBalanceAvailable(amount_minor=amount, exponent=2, currency="USD")
        assert requests[selector, PROFILE_URL] == 1
        expected_captures.update({f"claude:{account_id}", f"claude_prepaid_balance:{account_id}"})
    assert snapshot.raw_responses.keys() == expected_captures


async def test_prepaid_balance_raw_capture_is_claude_only(client: httpx.AsyncClient) -> None:
    response = await client.get(
        "/api/quota/v1/providers/codex/prepaid-balance/raw", headers={"Authorization": "Bearer test-bearer"}
    )

    assert response.status_code == 404


async def test_unknown_provider_is_not_found(client: httpx.AsyncClient) -> None:
    response = await client.get("/api/quota/v1/providers/codex/raw", headers={"Authorization": "Bearer test-bearer"})
    assert response.status_code == 404


async def test_capture_preserves_exact_bounded_upstream_bytes() -> None:
    body = b'{"value": 1, "spacing": "preserved"}\n'

    async def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, content=body, headers={"Content-Type": "application/json"}, request=request)

    factory = _CapturingClientFactory(transport=httpx.MockTransport(handler))
    url = "https://provider.example/usage"
    async with factory("test", {url}, 5.0) as upstream:
        response = await upstream.get(url)
        response.raise_for_status()

    raw = factory.responses["test"]
    assert raw.body == {"value": 1, "spacing": "preserved"}
    assert raw.body_base64 is not None
    assert base64.b64decode(raw.body_base64) == body
    assert raw.body_size_bytes == len(body)
    assert raw.truncated is False


def _make_snapshot(used_percent: float, fetched_at: datetime) -> QuotaSnapshot:
    return QuotaSnapshot(
        quotas=AllQuotas(
            fetched_at=fetched_at,
            providers=[
                ProviderQuota(
                    provider="claude",
                    last_output=ProviderFetch(
                        fetched_at=fetched_at,
                        result=FetchSuccess(
                            windows=[
                                QuotaWindow(used_percent=used_percent, reset_seconds=3600, window_seconds=5 * 3600)
                            ]
                        ),
                    ),
                )
            ],
        ),
        raw_responses={},
    )


async def _read_view(lines: AsyncIterator[str]) -> AllQuotasView:
    while True:
        event, data = await _read_event(lines)
        if event == "health":
            continue
        assert event == "view"
        return AllQuotasView.model_validate_json(data)


async def _read_event(lines: AsyncIterator[str]) -> tuple[str, str]:
    event: str | None = None
    data: str | None = None
    async for line in lines:
        if line.startswith("event: "):
            event = line.removeprefix("event: ")
        elif line.startswith("data: "):
            data = line.removeprefix("data: ")
        elif not line and event is not None:
            assert data is not None
            return event, data
    raise AssertionError("event stream ended before an event")


async def test_events_report_failed_initial_fetch_and_recover_after_new_view() -> None:
    class FlakyFetcher:
        def __init__(self) -> None:
            self.failed = True
            self.snapshot = _make_snapshot(45.0, datetime.now(UTC))

        async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
            del force_refresh
            if self.failed:
                raise OSError("provider backend is offline")
            return self.snapshot

    fetcher = FlakyFetcher()
    feed = SnapshotFeed(fetcher)
    app = create_app(fetcher=feed)
    auth = {"Authorization": "Bearer test-bearer"}

    async with (
        serve_app_in_loop(app) as url,
        httpx.AsyncClient(base_url=url) as client,
        client.stream("GET", "/api/quota/v1/events", headers=auth) as response,
    ):
        lines = response.aiter_lines().__aiter__()
        event, data = await _read_event(lines)
        assert event == "health"
        failed = SourceHealth.model_validate_json(data)
        assert failed.status is HealthStatus.UNAVAILABLE
        assert not failed.waiting
        assert failed.observed_at is None

        fetcher.failed = False
        refreshed = await client.get("/api/quota/v1/quotas", headers=auth)
        assert refreshed.status_code == 200
        event, _ = await _read_event(lines)
        assert event == "view"
        event, data = await _read_event(lines)
        assert event == "health"
        healthy = SourceHealth.model_validate_json(data)
        assert healthy.status is HealthStatus.HEALTHY
        assert not healthy.waiting
        assert healthy.freshness.value == "current"


async def test_events_send_current_view_and_broadcast_on_demand_refresh(monkeypatch: pytest.MonkeyPatch) -> None:
    class CountingProvider:
        name = "claude"
        account_id = None
        account_label = None
        plan_type = None
        account_tier = None

        def __init__(self) -> None:
            self.fetches = 0
            self.used_percent = 45.0
            self.fail = False

        async def fetch(self) -> ProviderFetch:
            self.fetches += 1
            if self.fail:
                return ProviderFetch(fetched_at=datetime.now(UTC), result=FetchError(error="provider unavailable"))
            return ProviderFetch(
                fetched_at=datetime.now(UTC),
                result=FetchSuccess(
                    windows=[QuotaWindow(used_percent=self.used_percent, reset_seconds=3600, window_seconds=5 * 3600)]
                ),
            )

    provider = CountingProvider()

    async def instantiate_accounts(*_args: object, **_kwargs: object) -> list[CountingProvider]:
        return [provider]

    monkeypatch.setattr(collector, "_instantiate_accounts", instantiate_accounts)
    service = QuotaService(Config())
    app = create_app(fetcher=service)
    feed: SnapshotFeed = app.state.snapshot_feed
    auth = {"Authorization": "Bearer test-bearer"}

    async with (
        serve_app_in_loop(app) as url,
        httpx.AsyncClient(base_url=url) as client,
        client.stream("GET", "/api/quota/v1/events", headers=auth) as first,
        client.stream("GET", "/api/quota/v1/events", headers=auth) as second,
    ):
        first_lines = first.aiter_lines().__aiter__()
        initial = await _read_view(first_lines)
        assert first.headers["content-type"].startswith("text/event-stream")
        assert first.headers["cache-control"] == "no-store"
        assert first.headers["x-accel-buffering"] == "no"
        initial_result = initial.providers[0].last_output.result
        assert isinstance(initial_result, FetchSuccess)
        assert initial_result.windows[0].used_percent == 45.0
        quotas_response = await client.get("/api/quota/v1/quotas", headers=auth)
        assert quotas_response.status_code == 200
        assert initial.providers[0].display == AllQuotasView.model_validate(quotas_response.json()).providers[0].display

        second_lines = second.aiter_lines().__aiter__()
        second_view = await _read_view(second_lines)
        assert second_view.providers[0].display == initial.providers[0].display
        assert provider.fetches == 1  # The second client used the service's fresh cache.

        service._cache_ttl = timedelta(0)
        provider.used_percent = 52.0
        quota_response = await client.get("/api/quota/v1/quotas", headers=auth)
        assert quota_response.status_code == 200
        first_update = await _read_view(first_lines)
        second_update = await _read_view(second_lines)
        first_update_result = first_update.providers[0].last_output.result
        assert isinstance(first_update_result, FetchSuccess)
        assert first_update_result.windows[0].used_percent == 52.0
        assert second_update.providers[0].display == first_update.providers[0].display
        assert provider.fetches == 2  # One refresh reached both clients.

        provider.fail = True
        stale_response = await client.get("/api/quota/v1/quotas", headers=auth)
        assert stale_response.status_code == 200
        stale_update = await _read_view(first_lines)
        assert (
            stale_update.providers[0].display
            == AllQuotasView.model_validate(stale_response.json()).providers[0].display
        )
        event, data = await _read_event(first_lines)
        assert event == "health"
        provider_health = SourceHealth.model_validate_json(data)
        assert provider_health.status is HealthStatus.DEGRADED
        assert provider_health.freshness.value == "current"
        stale_provider = stale_update.providers[0]
        assert isinstance(stale_provider.last_output.result, FetchError)
        assert stale_provider.last_success is not None
        assert stale_provider.last_success.result.windows[0].used_percent == 52.0
        assert provider.fetches == 3

    await feed.wait_for_subscribers(0)


@pytest.mark.parametrize("start_with_collector", [False, True])
async def test_initial_sse_and_collector_fetch_are_coalesced(start_with_collector: bool) -> None:
    class BlockingFetcher(FakeFetcher):
        def __init__(self) -> None:
            super().__init__()
            self.started = asyncio.Event()
            self.release = asyncio.Event()

        async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
            self.calls += 1
            self.started.set()
            await self.release.wait()
            return self.snapshot

    fetcher = BlockingFetcher()

    class TrackedFeed(SnapshotFeed):
        def __init__(self, source: BlockingFetcher) -> None:
            super().__init__(source)
            self.requests = 0
            self.second_request = asyncio.Event()

        async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
            self.requests += 1
            if self.requests == 2:
                self.second_request.set()
            return await super().fetch(force_refresh=force_refresh)

    feed = TrackedFeed(fetcher)
    collector = BackgroundCollector(feed, None, interval=timedelta(seconds=300), metrics=CollectorMetrics())

    if start_with_collector:
        collection = asyncio.create_task(collector.poll_once())
        await fetcher.started.wait()
        subscription_task = asyncio.create_task(feed.open_subscription())
    else:
        subscription_task = asyncio.create_task(feed.open_subscription())
        await fetcher.started.wait()
        collection = asyncio.create_task(collector.poll_once())
    await feed.second_request.wait()
    fetcher.release.set()
    subscription = await subscription_task
    await collection

    assert fetcher.calls == 1
    assert feed.latest is subscription.snapshot
    await feed.close_subscription(subscription.token)


async def test_background_collection_runs_without_clickhouse() -> None:
    fetcher = FakeFetcher()
    feed = SnapshotFeed(fetcher)
    collector = BackgroundCollector(feed, None, interval=timedelta(seconds=300), metrics=CollectorMetrics())
    app = create_app(fetcher=feed, collector=collector)
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://aiquota.test") as client:
        assert (await client.get("/readyz/quota")).status_code == 503
        async with app.router.lifespan_context(app):
            await feed.wait_after(0)
            assert collector.is_running
            assert feed.latest is not None
            assert (await client.get("/readyz/quota")).status_code == 200
    assert not collector.is_running


async def test_scheduled_only_polling_serves_every_read_from_the_collector(tmp_path: Path) -> None:
    config_path = tmp_path / "config.toml"
    config_path.write_text(
        "[polling]\npoll_interval_seconds = 900\nhistory_interval_seconds = 7200\n"
        "cache_ttl_seconds = 0\nrefresh_on_read = false\n"
    )
    polling = load(config_path).polling
    assert polling.poll_interval_seconds == 900
    assert polling.history_interval_seconds == 7200
    assert polling.cache_ttl_seconds == 0

    fetcher = FakeFetcher()
    feed = SnapshotFeed(fetcher)
    collector = BackgroundCollector(
        feed, None, interval=timedelta(seconds=polling.poll_interval_seconds), metrics=CollectorMetrics()
    )
    app = create_app(fetcher=feed, collector=collector, refresh_on_read=polling.refresh_on_read)
    headers = {"Authorization": "Bearer test-bearer"}
    read_paths = [
        "/api/quota/v1/quotas",
        "/api/quota/v1/providers/claude/raw",
        "/api/quota/v1/providers/claude/prepaid-balance/raw",
    ]
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://aiquota.test", headers=headers) as client:
        for path in [*read_paths, "/api/quota/v1/events"]:
            assert (await client.get(path)).status_code == 503
        assert fetcher.calls == 0

    async with serve_app_in_loop(app) as url, httpx.AsyncClient(base_url=url, headers=headers) as client:
        await feed.wait_after(0)
        quota_response = await client.get("/api/quota/v1/quotas")
        assert quota_response.status_code == 200
        view = AllQuotasView.model_validate_json(quota_response.content)
        observed_at = fetcher.snapshot.quotas.providers[0].last_output.fetched_at
        stale_at = observed_at + timedelta(minutes=30)
        assert view.providers[0].stale_at == stale_at
        assert refresh_view(view, observed_at + timedelta(minutes=15)).providers[0].stale_since is None
        for path in read_paths:
            assert (await client.get(path)).status_code == 200
        async with client.stream("GET", "/api/quota/v1/events") as response:
            assert response.status_code == 200
            assert (await _read_view(response.aiter_lines())).providers[0].stale_at == stale_at
        assert fetcher.calls == 1


async def test_clickhouse_failure_does_not_block_snapshot_publication() -> None:
    class FailingSink:
        def __init__(self) -> None:
            self.fail = True
            self.attempted = asyncio.Event()

        async def write(self, snapshot: QuotaSnapshot) -> int:
            del snapshot
            self.attempted.set()
            if self.fail:
                raise OSError("ClickHouse unavailable")
            return 1

    feed = SnapshotFeed(FakeFetcher())
    sink = FailingSink()
    collector = BackgroundCollector(feed, sink, interval=timedelta(seconds=300), metrics=CollectorMetrics())
    app = create_app(fetcher=feed, collector=collector)
    async with serve_app_in_loop(app) as url, httpx.AsyncClient(base_url=url) as client:
        await feed.wait_after(0)
        await sink.attempted.wait()
        assert feed.latest is not None
        assert not collector.has_persisted
        assert (await client.get("/readyz/quota")).status_code == 503
        async with client.stream("GET", "/api/quota/v1/events") as response:
            lines = response.aiter_lines().__aiter__()
            event, _ = await _read_event(lines)
            assert event == "view"
            event, data = await _read_event(lines)
            assert event == "health"
            degraded = SourceHealth.model_validate_json(data)
            assert degraded.status is HealthStatus.DEGRADED
            assert degraded.detail.startswith("Quota collection failed")

            sink.fail = False
            await collector.poll_once()
            event, _ = await _read_event(lines)
            assert event == "view"
            event, data = await _read_event(lines)
            assert event == "health"
            recovered = SourceHealth.model_validate_json(data)
            assert recovered.status is HealthStatus.HEALTHY


async def test_peak_transition_republishes_without_fetching(monkeypatch: pytest.MonkeyPatch) -> None:
    fetcher = FakeFetcher()
    feed = SnapshotFeed(fetcher)
    subscription = await feed.open_subscription()
    monkeypatch.setattr(
        collector, "_next_view_transition", lambda _snapshot: datetime.now(UTC) + timedelta(seconds=0.02)
    )
    transition_task = asyncio.create_task(feed.run_time_transitions())
    try:
        revision, snapshot = await asyncio.wait_for(feed.wait_after(subscription.revision), timeout=0.5)
        assert revision > subscription.revision
        assert snapshot is subscription.snapshot
        assert fetcher.calls == 1
    finally:
        transition_task.cancel()
        await asyncio.gather(transition_task, return_exceptions=True)
        await feed.close_subscription(subscription.token)


async def test_old_peak_timer_cannot_replace_a_newer_snapshot() -> None:
    fetcher = FakeFetcher()
    feed = SnapshotFeed(fetcher)
    subscription = await feed.open_subscription()
    assert subscription.snapshot is not None
    newer = _make_snapshot(60.0, datetime.now(UTC) + timedelta(seconds=1))
    newer_revision = await feed.publish(newer)

    await feed.publish_time_transition(subscription.snapshot, subscription.revision)

    assert feed.latest is newer
    with pytest.raises(TimeoutError):
        await asyncio.wait_for(feed.wait_after(newer_revision), timeout=0.01)
    await feed.close_subscription(subscription.token)


async def test_event_stream_updates_without_polling_and_disconnect_cleans_up(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(quota, "_VIEW_UPDATE_SECONDS", 0.01)
    fetcher = FakeFetcher()
    result = fetcher.snapshot.quotas.providers[0].last_output.result
    assert isinstance(result, FetchSuccess)
    result.windows[0].reset_at = datetime.now(UTC) + timedelta(hours=2)
    app = create_app(fetcher=fetcher)
    feed: SnapshotFeed = app.state.snapshot_feed
    async with (
        serve_app_in_loop(app) as url,
        httpx.AsyncClient(base_url=url) as client,
        client.stream("GET", "/api/quota/v1/events", headers={"Authorization": "Bearer test-bearer"}) as response,
    ):
        lines = response.aiter_lines().__aiter__()
        first = (await _read_view(lines)).providers[0].display_windows[0]
        second = (await _read_view(lines)).providers[0].display_windows[0]
        assert second.elapsed > first.elapsed
        assert fetcher.calls == 1  # Presentation updates do not poll providers per client.
    async with asyncio.timeout(1):
        await feed.wait_for_subscribers(0)


async def test_managed_codex_refresh_keeps_last_success_with_its_account(monkeypatch: pytest.MonkeyPatch) -> None:
    inventory = [
        {
            "provider": "codex",
            "auth_index": f"selector-{account}",
            "email": f"{account}@example.test",
            "id_token": {"chatgpt_account_id": account, "plan_type": plan},
        }
        for account, plan in [("a", "promax"), ("b", "plus")]
    ]
    usage = {"a": 10, "b": 80}
    calls: list[tuple[str, str]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v0/management/auth-files":
            return httpx.Response(200, json={"files": inventory})
        assert request.url.path == "/v0/management/api-call"
        payload = json.loads(request.content)
        assert payload["url"] == CODEX_USAGE_URL
        account = payload["header"]["ChatGPT-Account-Id"]
        calls.append((payload["auth_index"], account))
        if account not in usage:
            return httpx.Response(200, json={"status_code": 503, "body": "offline"})
        window = {"used_percent": usage[account], "limit_window_seconds": 18000}
        body = json.dumps({"rate_limit": {"primary_window": window}})
        return httpx.Response(200, json={"status_code": 200, "body": body})

    _mock_provider_http(monkeypatch, handler)
    service = QuotaService(
        Config.model_validate(
            {
                "cli_proxy_api": {"url": "http://cliproxy.test/v0/management"},
                "claude": {"enabled": False},
                "zai": {"enabled": False},
                "accounts": {"codex:a": {"label": "main", "tier": "Pro"}},
            }
        ),
        cli_proxy_api_key="management-key",
    )
    first = await service.fetch(force_refresh=True)
    assert sorted(calls) == [("selector-a", "a"), ("selector-b", "b")]
    a, b = first.quotas.providers
    assert (a.account_id, a.account_label, a.account_tier, a.plan_type) == ("a", "main", "Pro", "promax")
    assert (b.account_id, b.account_label, b.account_tier, b.plan_type) == ("b", "b@example.test", None, "plus")
    assert a.last_success is not None
    assert a.last_success.result.windows[0].used_percent == 10
    assert b.last_success is not None
    assert b.last_success.result.windows[0].used_percent == 80

    # A usage failure follows the account when the inventory order changes.
    inventory.reverse()
    del usage["a"]
    usage["b"] = 90
    failed = await service.fetch(force_refresh=True)
    refreshed, unavailable = failed.quotas.providers
    assert refreshed.account_id == "b"
    assert refreshed.last_success is not None
    assert refreshed.last_success.result.windows[0].used_percent == 90
    assert unavailable.account_id == "a"
    assert isinstance(unavailable.last_output.result, FetchError)
    assert unavailable.last_success == a.last_success
    assert failed.raw_responses["codex:a"].status_code == 503

    # A failure before identification has no reading of its own. The missing
    # account stays visible, but its old raw response must not be republished.
    calls.clear()
    del inventory[1]["id_token"]
    usage["b"] = 95
    partial = await service.fetch(force_refresh=True)
    assert calls == [("selector-b", "b")]
    assert set(partial.raw_responses) == {"codex:b"}
    current, unknown, retained = partial.quotas.providers
    assert current.account_id == "b"
    assert current.last_success is not None
    assert current.last_success.result.windows[0].used_percent == 95
    assert unknown.account_id is None
    assert unknown.last_success is None
    assert isinstance(unknown.last_output.result, FetchError)
    assert retained.last_output == unknown.last_output
    assert retained.last_success == a.last_success
    assert (retained.account_id, retained.account_label, retained.account_tier, retained.plan_type) == (
        "a",
        "main",
        "Pro",
        "promax",
    )

    # A complete inventory with just B retires both the stale and unidentified rows.
    inventory.pop()
    recovered = await service.fetch(force_refresh=True)
    assert [q.account_id for q in recovered.quotas.providers] == ["b"]
