"""Entrypoint for the dashboard image."""

import logging
from functools import partial
from importlib import resources
from pathlib import Path

import uvicorn

from dashboard.server.app import create_app
from dashboard.server.quota import quota_routes
from dashboard.server.settings import DashboardSettings, QuotaSettings
from finance.plaid.spend.configuration import load_configuration
from finance.plaid.spend.portfolio import CoinbaseClient
from finance.plaid.spend.service import SpendService


def frontend_dir() -> Path:
    return Path(str(resources.files("dashboard") / "frontend" / "dist"))


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    settings = DashboardSettings()
    quota = QuotaSettings()
    coinbase = settings.coinbase
    spend_service = SpendService(
        settings.database_url,
        load_configuration(settings.config_path),
        dashboard_url=f"{settings.web_oidc_public_base_url.rstrip('/')}/spending",
        coinbase_client=CoinbaseClient(api_key=coinbase.api_key, api_secret=coinbase.api_secret) if coinbase else None,
    )
    app = create_app(
        settings,
        quota_token=quota.api_bearer_token,
        quota_routes=partial(quota_routes, quota),
        spend_service=spend_service,
        frontend_dir=frontend_dir(),
    )
    uvicorn.run(app, host=settings.host, port=settings.port, log_level="info")


if __name__ == "__main__":
    main()
