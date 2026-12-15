"""Bearer-protected standalone server exposing Gmail and Calendar tools for agentplane.

The service reads its Airlock-minted Google access token once at startup. The mounted-token
reloader restarts the pod on Secret rotation within Airlock's refresh margin. Agentplane
checks Action policy before calling either mount with the separate MCP bearer.
"""

from __future__ import annotations

import logging
import os
import sys
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path

import uvicorn
from google.oauth2.credentials import Credentials
from googleapiclient.discovery import build
from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import JSONResponse
from starlette.routing import Mount, Route
from starlette.types import ASGIApp

from mcp_infra.static_bearer import StaticBearerGuard
from x.google_mcp_server import gmail as gmail_tools, google_calendar as calendar_tools
from x.google_mcp_server.gmail_client import GmailToolsClient
from x.google_mcp_server.google_calendar_client import CalendarToolsClient

logger = logging.getLogger(__name__)


def create_app(*, google_access_token: str, bearer: str) -> Starlette:
    # Bundled Discovery documents keep initialization and tool listing offline.
    def service(api: str, version: str):
        return build(
            api,
            version,
            credentials=Credentials(token=google_access_token),
            cache_discovery=False,
            static_discovery=True,
        )

    gmail_app = gmail_tools.build_mcp(GmailToolsClient(service("gmail", "v1"))).http_app(
        path="/mcp", stateless_http=True
    )
    calendar_app = calendar_tools.build_mcp(CalendarToolsClient(service("calendar", "v3"))).http_app(
        path="/mcp", stateless_http=True
    )

    async def healthz(request: Request) -> JSONResponse:
        del request
        return JSONResponse({"ok": True})

    @asynccontextmanager
    async def lifespan(app: Starlette) -> AsyncIterator[None]:
        del app
        async with gmail_app.lifespan(gmail_app), calendar_app.lifespan(calendar_app):
            yield

    protected_gmail: ASGIApp = StaticBearerGuard(gmail_app, token=bearer)
    protected_calendar: ASGIApp = StaticBearerGuard(calendar_app, token=bearer)
    return Starlette(
        routes=[
            Route("/healthz", healthz),
            Mount("/gmail", app=protected_gmail),
            Mount("/calendar", app=protected_calendar),
        ],
        lifespan=lifespan,
    )


def main() -> None:
    logging.basicConfig(level=os.environ.get("LOG_LEVEL", "INFO"), stream=sys.stderr)
    google_access_token = Path(os.environ["GOOGLE_MCP_TOKEN_FILE"]).read_text().strip()
    app = create_app(google_access_token=google_access_token, bearer=os.environ["GOOGLE_MCP_BEARER_TOKEN"])
    uvicorn.run(
        app, host=os.environ.get("GOOGLE_MCP_HOST", "0.0.0.0"), port=int(os.environ.get("GOOGLE_MCP_PORT", "8080"))
    )


if __name__ == "__main__":
    main()
