"""Entrypoint for the dashboard image."""

import logging
from functools import partial
from importlib import resources
from pathlib import Path

import uvicorn

from aiquota.server_main import quota_routes
from aiquota.settings import Settings
from dashboard.server.app import create_app
from finance.plaid.spend.configuration import load_configuration
from finance.plaid.spend.portfolio import CoinbaseClient
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.settings import SpendSettings


def frontend_dir() -> Path:
    return Path(str(resources.files("dashboard") / "frontend" / "dist"))


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    spend = SpendSettings()
    quota = Settings()
    coinbase = spend.coinbase
    spend_service = SpendService(
        spend.database_url,
        load_configuration(spend.config_path),
        dashboard_url=f"{spend.web_oidc_public_base_url.rstrip('/')}/spending",
        coinbase_client=CoinbaseClient(api_key=coinbase.api_key, api_secret=coinbase.api_secret) if coinbase else None,
    )
    app = create_app(
        spend,
        quota_token=quota.api_bearer_token,
        quota_routes=partial(quota_routes, quota),
        spend_service=spend_service,
        frontend_dir=frontend_dir(),
    )
    uvicorn.run(app, host=spend.host, port=spend.port, log_level="info")


if __name__ == "__main__":
    main()
