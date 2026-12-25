"""Shared browser session and domain-scoped API authorization for the dashboard."""

from __future__ import annotations

import hmac
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import APIRouter, FastAPI, HTTPException, Request, status
from fastapi.responses import FileResponse, HTMLResponse, JSONResponse, RedirectResponse, Response
from pydantic import SecretStr
from starlette.types import Scope

from dashboard.server.oidc_principal import (
    AuthentikOidcPrincipalResolver,
    InvalidOidcPrincipalError,
    OidcPrincipalVerificationUnavailableError,
)
from dashboard.server.settings import DashboardSettings
from dashboard.server.spend import build_router
from finance.plaid.spend.service import SpendService
from util.oidc_login import LoginConfig, current_session, install_login_routes
from util.vite_bundle_files import ViteBundleFiles

type Authorization = Callable[[Request], Awaitable[None]]


# Fragments select spending tabs and never reach the server. Keep the destination
# in this browser tab across the OIDC round trip. Only the authenticated app
# restores it, after validating the origin and route. No request text is interpolated.
_SIGN_IN = """<!doctype html>
<meta charset="utf-8">
<title>Sign in to Dashboard</title>
<a href="/auth/login">Sign in to Dashboard</a>
<script>
try {
  sessionStorage.setItem("dashboard-return-to", location.pathname + location.search + location.hash);
} catch {
  // If storage is unavailable, sign in and open Overview.
}
location.replace("/auth/login");
</script>
"""


def _unauthorized() -> HTTPException:
    return HTTPException(status.HTTP_401_UNAUTHORIZED, "Not authenticated", headers={"WWW-Authenticate": "Bearer"})


class DashboardAccess:
    def __init__(self, config: LoginConfig, *, quota_token: SecretStr, spend_token: SecretStr | None) -> None:
        self._config = config
        self._quota_token = quota_token.get_secret_value().encode()
        self._spend_token = spend_token.get_secret_value().encode() if spend_token is not None else None
        for token in (self._quota_token, self._spend_token):
            if token is not None and (len(token.split()) != 1 or token.strip() != token):
                raise ValueError("Machine bearer tokens must be nonempty and free of whitespace")
        if self._spend_token is not None and hmac.compare_digest(self._quota_token, self._spend_token):
            raise ValueError("Quota and spending machine bearer tokens must be distinct")

    async def quota(self, request: Request) -> None:
        await self._authorize(request, allow_quota=True)

    async def spend(self, request: Request) -> None:
        await self._authorize(request)

    async def spend_summary(self, request: Request) -> None:
        await self._authorize(request, allow_spend=True)

    async def _authorize(self, request: Request, *, allow_quota: bool = False, allow_spend: bool = False) -> None:
        if "authorization" not in request.headers:
            if current_session(request, self._config) is not None:
                return
            raise _unauthorized()
        authorization = request.headers["authorization"].split()
        if len(authorization) != 2 or authorization[0].casefold() != "bearer":
            raise _unauthorized()
        raw_token = authorization[1]
        token = raw_token.encode()
        if hmac.compare_digest(token, self._quota_token):
            if allow_quota:
                return
            raise _unauthorized()
        if self._spend_token is not None and hmac.compare_digest(token, self._spend_token):
            if allow_spend:
                return
            raise _unauthorized()
        resolver: AuthentikOidcPrincipalResolver = request.app.state.principal_resolver
        try:
            await resolver.resolve({"access_token": raw_token, "token_type": "Bearer"})
        except InvalidOidcPrincipalError as error:
            raise _unauthorized() from error
        except OidcPrincipalVerificationUnavailableError as error:
            raise HTTPException(status.HTTP_503_SERVICE_UNAVAILABLE, "OIDC verification unavailable") from error


def web_login_config(settings: DashboardSettings) -> LoginConfig:
    return LoginConfig(
        issuer=settings.web_oidc_issuer,
        client_id=settings.web_oidc_client_id.get_secret_value(),
        client_secret=settings.web_oidc_client_secret,
        session_secret=settings.web_oidc_session_secret,
        session_seconds=settings.web_oidc_session_seconds,
        public_base_url=settings.web_oidc_public_base_url,
        cookie_name="dashboard-session",
        public_paths=frozenset(),
        signed_out_text="You are signed out of the dashboard.",
        session_created_log="Authentik session created for the dashboard",
        allowed_subject=None,
    )


class AuthenticatedBundle(ViteBundleFiles):
    def __init__(self, directory: Path, login: LoginConfig) -> None:
        super().__init__(directory=directory)
        self._login = login

    async def get_response(self, path: str, scope: Scope) -> Response:
        if current_session(Request(scope), self._login) is None:
            return Response(status_code=status.HTTP_401_UNAUTHORIZED)
        return await super().get_response(path, scope)


def create_app(
    settings: DashboardSettings,
    *,
    quota_token: SecretStr,
    quota_routes: Callable[[Authorization], APIRouter],
    spend_service: SpendService,
    frontend_dir: Path,
) -> FastAPI:
    login = web_login_config(settings)
    access = DashboardAccess(login, quota_token=quota_token, spend_token=settings.view_bearer_token)
    resolver = AuthentikOidcPrincipalResolver(
        expected_issuer=settings.api_oidc_issuer,
        discovered_issuer=settings.api_oidc_discovered_issuer,
        jwks_uri=settings.api_oidc_jwks_uri,
        signing_algorithms=settings.api_signing_algorithms,
        client_id=settings.api_oidc_client_id,
    )

    @asynccontextmanager
    async def lifespan(_app: FastAPI) -> AsyncIterator[None]:
        async with spend_service.lifespan():
            yield

    app = FastAPI(title="Dashboard", openapi_url=None, docs_url=None, redoc_url=None, lifespan=lifespan)
    app.state.spend_service = spend_service
    app.state.principal_resolver = resolver

    install_login_routes(app, login)
    app.include_router(quota_routes(access.quota))
    app.include_router(build_router(authorize=access.spend, authorize_summary=access.spend_summary))

    @app.get("/healthz")
    async def healthz() -> dict[str, str]:
        return {"status": "ok"}

    @app.get("/readyz")
    async def readyz() -> dict[str, str]:
        return {"status": "ready"}

    @app.get("/readyz/spend")
    async def spend_readyz() -> JSONResponse:
        ready = spend_service.listening.is_set()
        return JSONResponse({"status": "ready" if ready else "unavailable"}, status_code=200 if ready else 503)

    @app.get("/api/session")
    async def session_probe(request: Request) -> Response:
        authenticated = current_session(request, login) is not None
        return Response(
            status_code=status.HTTP_200_OK if authenticated else status.HTTP_401_UNAUTHORIZED,
            headers={"Cache-Control": "no-store"},
        )

    @app.get("/")
    @app.get("/aiquota")
    @app.get("/quotas")
    @app.get("/spending")
    @app.get("/spending/transactions")
    @app.get("/spending/configuration")
    @app.get("/spending/sustainability")
    @app.get("/spending/net-worth")
    async def frontend(request: Request) -> Response:
        if current_session(request, login) is None:
            if request.url.path != "/":
                return HTMLResponse(_SIGN_IN, headers={"Cache-Control": "no-store", "Referrer-Policy": "no-referrer"})
            return RedirectResponse(url="/auth/login", status_code=status.HTTP_303_SEE_OTHER)
        return FileResponse(frontend_dir / "index.html", headers={"Cache-Control": "no-store"})

    @app.get("/favicon.ico")
    async def favicon() -> Response:
        return Response(status_code=status.HTTP_204_NO_CONTENT)

    app.mount("/static", AuthenticatedBundle(frontend_dir, login), name="dashboard-ui")
    return app
