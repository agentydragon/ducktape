"""Authentik-authenticated Plaid card-spend web UI and desktop API."""

from __future__ import annotations

import asyncio
import json
import logging
import sys
from collections.abc import AsyncGenerator, AsyncIterator
from contextlib import asynccontextmanager
from datetime import UTC, datetime
from pathlib import Path
from typing import Annotated, cast

import uvicorn
from fastapi import Depends, FastAPI, HTTPException, Query, Request, status
from fastapi.responses import FileResponse, JSONResponse, Response, StreamingResponse
from starlette.types import Lifespan

from finance.plaid.spend.allowance import EstimatePeriodId, PeriodId, TransactionPeriodId
from finance.plaid.spend.configuration import load_configuration
from finance.plaid.spend.models import SpendConfigurationView, SpendTransactionsView, SpendView
from finance.plaid.spend.net_worth import NetWorthHistory
from finance.plaid.spend.oidc_principal import (
    AuthentikOidcPrincipalResolver,
    InvalidOidcPrincipalError,
    OidcPrincipalVerificationUnavailableError,
    VerifiedOidcPrincipal,
)
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.portfolio import CoinbaseClient
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.settings import SpendSettings
from finance.plaid.spend.sustainability import SustainabilityDashboard, SustainabilityView
from util.oidc_login import LoginConfig, current_session, install_login
from util.vite_bundle_files import ViteBundleFiles

_UI_DIR = Path(__file__).resolve().parent / "ui" / "dist"


async def _require_api_principal(request: Request) -> VerifiedOidcPrincipal:
    resolver: AuthentikOidcPrincipalResolver = request.app.state.principal_resolver
    authorization = request.headers.get("authorization", "").split()
    if len(authorization) != 2 or authorization[0].casefold() != "bearer":
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail="Bearer token required",
            headers={"WWW-Authenticate": "Bearer"},
        )
    try:
        return await resolver.resolve({"access_token": authorization[1], "token_type": "Bearer"})
    except InvalidOidcPrincipalError as error:
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail="Bearer token is invalid",
            headers={"WWW-Authenticate": "Bearer"},
        ) from error
    except OidcPrincipalVerificationUnavailableError as error:
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE, detail="OIDC verification unavailable"
        ) from error


async def _spend_service(request: Request) -> SpendService:
    return cast(SpendService, request.app.state.spend_service)


async def _require_spend_access(request: Request) -> None:
    if request.headers.get("authorization"):
        await _require_api_principal(request)
    elif current_session(request, cast(LoginConfig, request.app.state.web_login_config)) is None:
        raise HTTPException(status_code=status.HTTP_401_UNAUTHORIZED, detail="Not authenticated")


SpendAccess = Annotated[None, Depends(_require_spend_access)]
SpendReader = Annotated[SpendService, Depends(_spend_service)]


def _web_login_config(settings: SpendSettings) -> LoginConfig:
    return LoginConfig(
        issuer=settings.web_oidc_issuer,
        client_id=settings.web_oidc_client_id.get_secret_value(),
        client_secret=settings.web_oidc_client_secret,
        session_secret=settings.web_oidc_session_secret,
        session_seconds=settings.web_oidc_session_seconds,
        public_base_url=settings.web_oidc_public_base_url,
        cookie_name="plaid-spend-session",
        public_paths={"/healthz"},
        auth_handled_paths={
            "/api/v2/view",
            "/api/v2/events",
            "/api/v1/configuration",
            "/api/v2/transactions",
            "/api/v1/pace-history",
            "/api/v1/spending-history",
            "/api/v1/net-worth",
            "/api/v1/sustainability",
            "/api/v1/sustainability/windows",
        },
        signed_out_text="You are signed out of Plaid Spend.",
        session_created_log="Authentik session created for Plaid Spend",
        allowed_subject=None,
    )


def create_app(settings: SpendSettings, *, service: SpendService) -> FastAPI:
    resolver = AuthentikOidcPrincipalResolver(
        expected_issuer=settings.api_oidc_issuer,
        discovered_issuer=settings.api_oidc_discovered_issuer,
        jwks_uri=settings.api_oidc_jwks_uri,
        signing_algorithms=settings.api_signing_algorithms,
        client_id=settings.api_oidc_client_id,
    )

    @asynccontextmanager
    async def lifespan(_app: FastAPI) -> AsyncIterator[None]:
        async with service.lifespan():
            yield

    app = build_app(lifespan=lifespan)
    app.state.spend_service = service
    app.state.principal_resolver = resolver
    web_login_config = _web_login_config(settings)
    app.state.web_login_config = web_login_config
    install_login(app, web_login_config)

    @app.get("/", include_in_schema=False)
    async def root() -> FileResponse:
        return FileResponse(_UI_DIR / "index.html", headers={"Cache-Control": "no-store"})

    app.mount("/static", ViteBundleFiles(directory=_UI_DIR), name="spend-ui")

    @app.get("/favicon.ico", include_in_schema=False)
    async def favicon() -> Response:
        return Response(status_code=204)

    return app


def build_app(*, lifespan: Lifespan[FastAPI] | None) -> FastAPI:
    """Register the public HTTP contract shared by the deployed app and schema export."""
    app = FastAPI(title="Plaid Spend", docs_url=None, redoc_url=None, lifespan=lifespan)

    @app.get("/healthz")
    async def healthz(reader: SpendReader) -> JSONResponse:
        running = reader.is_running
        return JSONResponse({"ok": running}, status_code=200 if running else status.HTTP_503_SERVICE_UNAVAILABLE)

    @app.get("/api/v2/view", response_model=SpendView)
    async def get_view(
        _access: SpendAccess, reader: SpendReader, estimate_period_id: EstimatePeriodId | None = None
    ) -> SpendView:
        return await reader.read_view(estimate_period_id=estimate_period_id)

    @app.get("/api/v1/configuration", response_model=SpendConfigurationView)
    async def get_configuration(_access: SpendAccess, reader: SpendReader) -> SpendConfigurationView:
        return reader.read_configuration()

    @app.get("/api/v2/transactions", response_model=SpendTransactionsView)
    async def get_transactions(
        _access: SpendAccess, reader: SpendReader, period: TransactionPeriodId = PeriodId.ROLLING_30D
    ) -> SpendTransactionsView:
        return await reader.read_transactions(period)

    @app.get("/api/v1/pace-history", response_model=PaceHistory | None)
    async def get_pace_history(_access: SpendAccess, reader: SpendReader) -> PaceHistory | None:
        # Preserve the existing desktop endpoint's fixed 30-day contract.
        return await reader.read_pace_history(history_days=30)

    @app.get("/api/v1/spending-history", response_model=PaceHistory | None)
    async def get_spending_history(_access: SpendAccess, reader: SpendReader, history_days: int) -> PaceHistory | None:
        if history_days not in (7, 30, 90, 365):
            raise HTTPException(status_code=422, detail="history_days must be 7, 30, 90, or 365")
        return await reader.read_pace_history(history_days=history_days)

    @app.get("/api/v1/net-worth", response_model=NetWorthHistory, response_model_exclude_unset=True)
    async def get_net_worth(_access: SpendAccess, reader: SpendReader, response: Response) -> NetWorthHistory:
        response.headers["Cache-Control"] = "no-store"
        return await reader.read_net_worth()

    @app.get("/api/v1/sustainability", response_model=SustainabilityView)
    async def get_sustainability(
        _access: SpendAccess, reader: SpendReader, window_days: Annotated[int | None, Query(ge=1, le=730)] = None
    ) -> SustainabilityView:
        try:
            return await reader.read_sustainability(window_days)
        except ValueError as error:
            raise HTTPException(status_code=422, detail="Window is not configured for sustainability.") from error

    @app.get("/api/v1/sustainability/windows", response_model=SustainabilityDashboard)
    async def get_sustainability_dashboard(_access: SpendAccess, reader: SpendReader) -> SustainabilityDashboard:
        return await reader.read_sustainability_dashboard()

    @app.get("/api/v2/events")
    async def events(
        request: Request, _access: SpendAccess, reader: SpendReader, estimate_period_id: EstimatePeriodId | None = None
    ) -> StreamingResponse:
        return StreamingResponse(
            _event_stream(request, reader, estimate_period_id),
            media_type="text/event-stream",
            headers={"Cache-Control": "no-cache, no-transform", "Connection": "keep-alive", "X-Accel-Buffering": "no"},
        )

    return app


async def _event_stream(
    request: Request, service: SpendService, estimate_period_id: EstimatePeriodId | None = None
) -> AsyncGenerator[str]:
    queue = service.subscribe()
    initial_sent = False
    last_report_day = None
    try:
        while not await request.is_disconnected():
            if initial_sent or not service.listening.is_set():
                try:
                    await asyncio.wait_for(queue.get(), timeout=15)
                except TimeoutError:
                    if not service.listening.is_set() or last_report_day == service.report_day(datetime.now(UTC)):
                        yield ": keepalive\n\n"
                        continue

            if not service.listening.is_set():
                continue
            revision = service.revision
            view = await service.read_view(estimate_period_id=estimate_period_id)
            if service.listening.is_set() and service.revision == revision:
                initial_sent = True
                last_report_day = service.report_day(view.generated_at)
                yield _sse_view(view)
    finally:
        service.unsubscribe(queue)


def _sse_view(view: SpendView) -> str:
    data = json.dumps(view.model_dump(mode="json"), separators=(",", ":"), ensure_ascii=False)
    return f"event: view\ndata: {data}\n\n"


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s", stream=sys.stderr)
    settings = SpendSettings()
    configuration = load_configuration(settings.config_path)
    coinbase = settings.coinbase
    coinbase_client = (
        CoinbaseClient(api_key=coinbase.api_key, api_secret=coinbase.api_secret) if coinbase is not None else None
    )
    service = SpendService(
        settings.database_url,
        configuration,
        dashboard_url=settings.web_oidc_public_base_url,
        coinbase_client=coinbase_client,
    )
    uvicorn.run(create_app(settings, service=service), host=settings.host, port=settings.port, log_level="info")


if __name__ == "__main__":
    main()
