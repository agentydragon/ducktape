"""Exercise the shared dashboard and credentials through the HTTP boundary."""

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from datetime import UTC, date, datetime
from functools import partial
from typing import cast
from zoneinfo import ZoneInfo

import httpx
import pytest
import pytest_bazel
from fastapi import FastAPI
from pydantic import SecretStr

from dashboard.aiquota.collector import SnapshotFeed
from dashboard.aiquota.models import AllQuotas, QuotaSnapshot
from dashboard.health import HealthStatus, SourceHealth
from dashboard.server.app import create_app, web_login_config
from dashboard.server.main import frontend_dir
from dashboard.server.oidc_principal import InvalidOidcPrincipalError, VerifiedOidcPrincipal
from dashboard.server.quota import create_router
from dashboard.server.settings import DashboardSettings
from finance.plaid.spend.allowance import EstimatePeriodId, Period, PeriodId, TransactionPeriodId
from finance.plaid.spend.configuration import SpendConfiguration
from finance.plaid.spend.models import (
    SpendConfigurationView,
    SpendTransactionsView,
    SpendView,
    TransactionPeriodSummary,
    UnconfiguredSpending,
)
from finance.plaid.spend.net_worth import NetWorthHistory
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.sustainability import SustainabilityDashboard, SustainabilityView, disabled_view
from testing.asgi import serve_app_in_loop
from testing.oidc_session import login_cookie


class _Reader:
    revision = 0

    def __init__(self) -> None:
        self.listening = asyncio.Event()
        self.listener_error: str | None = None
        self._subscribers: set[asyncio.Queue[None]] = set()

    @asynccontextmanager
    async def lifespan(self) -> AsyncIterator[None]:
        yield

    def subscribe(self) -> asyncio.Queue[None]:
        queue: asyncio.Queue[None] = asyncio.Queue()
        self._subscribers.add(queue)
        return queue

    def unsubscribe(self, queue: asyncio.Queue[None]) -> None:
        self._subscribers.remove(queue)

    def recover(self) -> None:
        self.listening.set()
        for queue in self._subscribers:
            queue.put_nowait(None)

    def view_expired(self, view: SpendView, now: datetime) -> bool:
        return False

    async def read_view(self, *, estimate_period_id: EstimatePeriodId | None = None) -> SpendView:
        del estimate_period_id
        return SpendView(generated_at=datetime(2026, 10, 15, tzinfo=UTC), cards=[], spending=UnconfiguredSpending())

    def read_configuration(self) -> SpendConfigurationView:
        return SpendConfigurationView(time_zone="UTC", cards=[], allowance=None)

    async def read_transactions(self, period: TransactionPeriodId = PeriodId.ROLLING_30D) -> SpendTransactionsView:
        today = date(2026, 10, 15)
        return SpendTransactionsView(
            generated_at=datetime(2026, 10, 15, tzinfo=UTC),
            requested_period_id=period,
            period=Period.for_id(PeriodId(period), today, date(2026, 10, 1)),
            summary=TransactionPeriodSummary(
                transaction_count=0,
                net_allowance_spend_minor_units=0,
                unmatched_charge_count=0,
                unmatched_charge_minor_units=0,
            ),
            spending=UnconfiguredSpending(),
            rows=[],
        )

    async def read_pace_history(self, history_days: int) -> PaceHistory | None:
        return None

    async def read_net_worth(self) -> NetWorthHistory:
        return NetWorthHistory(days=[])

    async def read_sustainability(self, window_days: int | None = None) -> SustainabilityView:
        if window_days is not None and window_days not in (30, 90, 365):
            raise ValueError("window must be configured")
        now = datetime.now(UTC)
        return disabled_view(now, "UTC", now.date())

    async def read_sustainability_dashboard(self) -> SustainabilityDashboard:
        return SustainabilityDashboard(default_window_days=90, windows=[await self.read_sustainability()])


class _Resolver:
    async def resolve(self, token_response: dict[str, str]) -> VerifiedOidcPrincipal:
        if token_response["access_token"] not in {"example-valid-token", "example-quota-token", "example-spend-token"}:
            raise InvalidOidcPrincipalError
        return VerifiedOidcPrincipal(issuer="https://idp.test", subject="example-user")


class _QuotaFetcher:
    async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
        return QuotaSnapshot(quotas=AllQuotas(fetched_at=datetime.now(UTC), providers=[]), raw_responses={})


@pytest.fixture
def settings() -> DashboardSettings:
    return DashboardSettings(
        DATABASE_URL="postgresql://test-user@127.0.0.1:1/test-db",
        view_bearer_token=SecretStr("example-spend-token"),
        api_oidc_issuer="https://idp.test",
        api_oidc_client_id="desktop-client",
        api_oidc_discovered_issuer="https://idp.test",
        api_oidc_jwks_uri="https://idp.test/jwks",
        web_oidc_issuer="https://idp.test",
        web_oidc_public_base_url="http://app.test",
        web_oidc_client_id=SecretStr("browser-client"),
        web_oidc_client_secret=SecretStr("example-client-secret"),
        web_oidc_session_secret=SecretStr("example-session-secret"),
    )


@pytest.fixture
def reader() -> _Reader:
    return _Reader()


@pytest.fixture
def app(settings: DashboardSettings, reader: _Reader) -> FastAPI:
    app = _create_app(settings, cast(SpendService, reader))
    app.state.principal_resolver = _Resolver()
    return app


def _create_app(settings: DashboardSettings, reader: SpendService) -> FastAPI:
    return create_app(
        settings,
        quota_token=SecretStr("example-quota-token"),
        quota_routes=partial(create_router, feed=SnapshotFeed(_QuotaFetcher())),
        spend_service=reader,
        frontend_dir=frontend_dir(),
    )


@pytest.fixture
def cookie(settings: DashboardSettings) -> dict[str, str]:
    config = web_login_config(settings)
    signed = login_cookie(config.session_secret, issuer=config.issuer, subject="example-user", username="example-user")
    return {"Cookie": f"{config.session_cookie_name}={signed}"}


async def _next_event(lines: AsyncIterator[str]) -> tuple[str, str]:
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


async def test_session_probe_checks_only_browser_cookie_and_never_caches(app: FastAPI, cookie: dict[str, str]) -> None:
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://app.test") as client:
        for headers in ({}, {"Authorization": "Bearer example-valid-token"}):
            response = await client.get("/api/session", headers=headers)
            assert response.status_code == 401
            assert response.headers["Cache-Control"] == "no-store"
            assert response.content == b""
        response = await client.get("/api/session", headers=cookie)
        assert response.status_code == 200
        assert response.headers["Cache-Control"] == "no-store"
        assert response.content == b""


async def test_dashboard_pages_require_shared_browser_session(app: FastAPI, cookie: dict[str, str]) -> None:
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://app.test") as client:
        page_paths = (
            "/",
            "/aiquota",
            "/spending",
            "/spending/transactions",
            "/spending/configuration",
            "/spending/sustainability?window_days=365",
            "/spending/net-worth",
        )
        for path in page_paths:
            logged_out = await client.get(path, headers={"Authorization": "Bearer example-quota-token"})
            if path == "/":
                assert logged_out.status_code == 303
                assert logged_out.headers["Location"] == "/auth/login"
            else:
                assert logged_out.status_code == 200
                assert logged_out.headers["Cache-Control"] == "no-store"
                assert 'sessionStorage.setItem("dashboard-return-to"' in logged_out.text
                assert 'location.replace("/auth/login")' in logged_out.text
                assert "/static/" not in logged_out.text
                assert (await client.get(f"{path}?next=https://example.org")).text == logged_out.text
            logged_in = await client.get(path, headers=cookie)
            assert logged_in.status_code == 200
            assert logged_in.headers["Cache-Control"] == "no-store"
            assert "/static/main.js" in logged_in.text
            assert "/static/main.css" in logged_in.text
        assert (await client.get("/quotas")).status_code == 404
        assert (await client.get("/quotas", headers=cookie)).status_code == 404
        assert (await client.get("/static/main.js")).status_code == 401
        assert (
            (await client.get("/static/main.js", headers=cookie)).headers["content-type"].startswith("text/javascript")
        )
        assert (await client.get("/static/main.css", headers=cookie)).headers["content-type"].startswith("text/css")
        assert (await client.post("/auth/logout", headers={**cookie, "Origin": "http://other.test"})).status_code == 403
        logout = await client.post("/auth/logout", headers={**cookie, "Origin": "http://app.test"})
        assert logout.status_code == 303
        assert logout.headers["Location"] == "/auth/signed-out"


async def test_read_routes_accept_oidc_and_only_their_own_machine_scope(app: FastAPI, cookie: dict[str, str]) -> None:
    paths = (
        "/api/spend/v2/view",
        "/api/spend/v1/configuration",
        "/api/spend/v2/transactions",
        "/api/spend/v1/pace-history",
        "/api/spend/v1/spending-history?history_days=90",
        "/api/spend/v1/net-worth",
        "/api/spend/v1/sustainability",
        "/api/spend/v1/sustainability/windows",
    )
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://app.test") as client:
        quota = {"Authorization": "Bearer example-quota-token"}
        spend = {"Authorization": "Bearer example-spend-token"}
        desktop = {"Authorization": "Bearer example-valid-token"}
        assert (await client.get("/api/quota/v1/quotas", headers=quota)).status_code == 200
        assert (await client.get("/api/quota/v1/quotas", headers=desktop)).status_code == 200
        assert (await client.get("/api/quota/v1/quotas", headers=cookie)).status_code == 200
        assert (await client.get("/api/quota/v1/quotas", headers=spend)).status_code == 401
        assert (await client.get("/api/quota/v1/events", headers=spend)).status_code == 401
        assert (await client.get("/api/spend/v2/events", headers=quota)).status_code == 401
        for path in paths:
            assert (await client.get(path)).status_code == 401
            assert (await client.get(path, headers=desktop)).status_code == 200
            assert (await client.get(path, headers=quota)).status_code == 401
            machine_allowed = path in {"/api/spend/v2/view", "/api/spend/v1/pace-history"}
            assert (await client.get(path, headers=spend)).status_code == (200 if machine_allowed else 401)
            assert (await client.get(path, headers=cookie)).status_code == 200
            assert (await client.get(path, headers={"Authorization": "Bearer bad-token", **cookie})).status_code == 401
        assert (await client.get("/api/spend/v1/sustainability?window_days=7", headers=cookie)).status_code == 422
        assert (await client.get("/api/spend/v1/spending-history", headers=cookie)).status_code == 422
        assert (await client.get("/api/spend/v1/spending-history?history_days=42", headers=cookie)).status_code == 422
        history = await client.get("/api/spend/v1/net-worth", headers=cookie)
        assert history.headers["Cache-Control"] == "no-store"
        assert history.json() == {"days": []}
        assert (await client.get("/api/spend/v2/events")).status_code == 401
        assert (await client.get("/api/spend/v1/unknown", headers=spend)).status_code == 404


async def test_quota_stream_delivers_while_spending_waits_for_postgres(app: FastAPI, reader: _Reader) -> None:
    async with serve_app_in_loop(app) as origin, httpx.AsyncClient(base_url=origin) as client:
        assert (await client.get("/readyz")).status_code == 200
        assert (await client.get("/readyz/spend")).status_code == 503
        async with (
            client.stream(
                "GET", "/api/spend/v2/events", headers={"Authorization": "Bearer example-spend-token"}
            ) as spend,
            client.stream(
                "GET", "/api/quota/v1/events", headers={"Authorization": "Bearer example-quota-token"}
            ) as quota,
        ):
            assert spend.headers["content-type"].startswith("text/event-stream")
            assert quota.headers["content-type"].startswith("text/event-stream")
            quota_lines = quota.aiter_lines().__aiter__()
            event, data = await _next_event(quota_lines)
            assert event == "view"
            event, data = await _next_event(quota_lines)
            assert event == "health"
            quota_health = SourceHealth.model_validate_json(data)
            assert quota_health.source == "quota"
            assert quota_health.status is HealthStatus.UNAVAILABLE
            assert not quota_health.waiting
            spend_lines = spend.aiter_lines().__aiter__()
            event, data = await _next_event(spend_lines)
            assert event == "health"
            waiting_health = SourceHealth.model_validate_json(data)
            assert waiting_health.source == "spend"
            assert waiting_health.status is HealthStatus.UNAVAILABLE
            assert waiting_health.waiting
            reader.recover()
            event, data = await _next_event(spend_lines)
            assert event == "view"
            event, data = await _next_event(spend_lines)
            assert event == "health"
            spend_health = SourceHealth.model_validate_json(data)
            assert spend_health.status is HealthStatus.HEALTHY
            assert not spend_health.waiting


async def test_spend_db_outage_does_not_block_quota_startup(settings: DashboardSettings) -> None:
    reader = SpendService(
        settings.database_url,
        SpendConfiguration(time_zone=ZoneInfo("UTC"), cards=[]),
        dashboard_url="http://app.test/spending",
    )
    app = _create_app(settings, reader)
    async with (
        app.router.lifespan_context(app),
        httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://app.test") as client,
    ):
        assert (await client.get("/readyz")).status_code == 200
        assert (await client.get("/readyz/spend")).status_code == 503
        quotas = await client.get("/api/quota/v1/quotas", headers={"Authorization": "Bearer example-quota-token"})
        assert quotas.status_code == 200


async def test_spending_machine_access_is_opt_in(settings: DashboardSettings, reader: _Reader) -> None:
    settings.view_bearer_token = None
    app = _create_app(settings, cast(SpendService, reader))
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://app.test") as client:
        response = await client.get("/api/spend/v2/view", headers={"Authorization": "Bearer example-spend-token"})
        assert response.status_code == 401


def test_machine_scope_credentials_must_be_distinct(settings: DashboardSettings, reader: _Reader) -> None:
    settings.view_bearer_token = SecretStr("example-quota-token")
    with pytest.raises(ValueError, match="must be distinct"):
        _create_app(settings, cast(SpendService, reader))


if __name__ == "__main__":
    pytest_bazel.main()
