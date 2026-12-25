"""Dashboard HTTP access with path-scoped machine credentials."""

import os

import httpx

from dashboard.aiquota.render.view_model import AllQuotasView

API_URL = os.environ.get("DASHBOARD_API_URL", "https://dashboard.allegedly.works").rstrip("/")
QUOTAS_PATH = "/api/quota/v1/quotas"
SPENDING_PATH = "/api/spend/v2/view"
HISTORY_PATH = "/api/spend/v1/pace-history"


def machine_token() -> str | None:
    """An explicitly supplied credential must never fall back to the desktop session."""
    token = os.environ.get("DASHBOARD_BEARER_TOKEN")
    if token is not None and (not token or not token.isascii() or not token.isprintable() or " " in token):
        raise RuntimeError("Invalid DASHBOARD_BEARER_TOKEN")
    return token


def require_desktop() -> None:
    if machine_token() is not None:
        raise RuntimeError("Unset DASHBOARD_BEARER_TOKEN to use the desktop session")


def machine_client(token: str, *, url: str = API_URL, timeout: float = 15) -> httpx.AsyncClient:
    if not token:
        raise ValueError("Dashboard API bearer token is empty")
    return httpx.AsyncClient(base_url=url, headers={"Authorization": f"Bearer {token}"}, timeout=timeout)


async def get_snapshot(client: httpx.AsyncClient, path: str) -> httpx.Response:
    try:
        response = await client.get(path)
    except httpx.LocalProtocolError:
        pass
    else:
        response.raise_for_status()
        return response
    # HTTPX may include the Authorization header. Raise outside the handler to drop __context__.
    raise httpx.LocalProtocolError("Invalid Dashboard HTTP request. Check the remote API URL and bearer token.")


async def fetch_quotas(token: str, *, url: str = API_URL) -> AllQuotasView:
    async with machine_client(token, url=url, timeout=5) as client:
        response = await get_snapshot(client, QUOTAS_PATH)
        return AllQuotasView.model_validate_json(response.content)
