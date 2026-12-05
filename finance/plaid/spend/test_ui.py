"""Smoke-check the assets packaged with the Spend service."""

import base64
import json
import time
from datetime import UTC, date, datetime
from typing import cast

import httpx
import pytest
import pytest_bazel
from itsdangerous import TimestampSigner
from pydantic import SecretStr

from finance.plaid.spend.allowance import EstimatePeriodId, Period, PeriodId, TransactionPeriodId
from finance.plaid.spend.app import _UI_DIR, _web_login_config, create_app
from finance.plaid.spend.models import (
    SpendConfigurationView,
    SpendTransactionsView,
    SpendView,
    TransactionPeriodSummary,
    UnconfiguredSpending,
)
from finance.plaid.spend.net_worth import NetWorthHistory
from finance.plaid.spend.oidc_principal import InvalidOidcPrincipalError, VerifiedOidcPrincipal
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.settings import SpendSettings
from finance.plaid.spend.sustainability import SustainabilityDashboard, SustainabilityView, disabled_view
from util.oidc_login import LoginSession


def test_ui_bundle() -> None:
    assert (_UI_DIR / "index.html").is_file()
    assert (_UI_DIR / "main.js").is_file()
    assert (_UI_DIR / "main.css").is_file()
    html = (_UI_DIR / "index.html").read_text("utf-8")
    assert "/static/main.js" in html
    assert "/static/main.css" in html


class _Reader:
    is_running = False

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
        if token_response["access_token"] != "example-valid-token":
            raise InvalidOidcPrincipalError
        return VerifiedOidcPrincipal(issuer="https://idp.test", subject="example-user")


@pytest.mark.asyncio
async def test_one_api_route_accepts_bearer_or_signed_session() -> None:
    settings = SpendSettings(
        DATABASE_URL="postgres://unused",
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
    reader = _Reader()
    app = create_app(settings, service=cast(SpendService, reader))
    app.state.principal_resolver = _Resolver()
    config = _web_login_config(settings)
    payload = LoginSession(
        issuer=config.issuer, subject="example-user", username="example-user", expires_at=time.time() + 600
    ).model_dump()
    signed = TimestampSigner(config.session_secret.get_secret_value()).sign(
        base64.b64encode(json.dumps({"user": payload}).encode())
    )
    cookie = {"Cookie": f"{config.session_cookie_name}={signed.decode()}"}
    paths = (
        "/api/v2/view",
        "/api/v1/configuration",
        "/api/v2/transactions",
        "/api/v1/pace-history",
        "/api/v1/spending-history?history_days=90",
        "/api/v1/net-worth",
        "/api/v1/sustainability",
        "/api/v1/sustainability/windows",
    )
    async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://app.test") as client:
        assert (await client.get("/healthz")).status_code == 503
        reader.is_running = True
        assert (await client.get("/healthz")).status_code == 200
        for path in paths:
            assert (await client.get(path)).status_code == 401
            assert (await client.get(path, headers={"Authorization": "Bearer example-valid-token"})).status_code == 200
            assert (await client.get(path, headers=cookie)).status_code == 200
            assert (await client.get(path, headers={"Authorization": "Bearer bad-token", **cookie})).status_code == 401
        assert (await client.get("/api/v1/sustainability?window_days=7", headers=cookie)).status_code == 422
        assert (await client.get("/api/v1/spending-history", headers=cookie)).status_code == 422
        assert (await client.get("/api/v1/spending-history?history_days=42", headers=cookie)).status_code == 422
        history = await client.get("/api/v1/net-worth", headers=cookie)
        assert history.headers["Cache-Control"] == "no-store"
        assert history.json() == {"days": []}
        assert (await client.get("/api/v2/events")).status_code == 401
        assert (await client.get("/api/v1/web/view", headers=cookie)).status_code == 404


if __name__ == "__main__":
    pytest_bazel.main()
