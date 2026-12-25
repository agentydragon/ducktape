"""The public dashboard uses an owner-bound Authentik session, separate from bearer APIs."""

import asyncio
import secrets
import time
from collections.abc import MutableMapping
from dataclasses import dataclass, field
from urllib.parse import urlsplit

from fastapi import FastAPI
from pydantic import SecretStr
from starlette.datastructures import MutableHeaders
from starlette.requests import HTTPConnection, Request
from starlette.responses import RedirectResponse, Response
from starlette.types import ASGIApp, Message, Receive, Scope, Send
from starlette.websockets import WebSocket

from util.oidc_login import LoginConfig, LoginSession, install_login_routes

_COOKIE = "__Host-attendant_dashboard"


def owner_config(origin: str, env: MutableMapping[str, str]) -> LoginConfig:
    # The browser and desktop subprocesses must not inherit the OIDC secrets.
    config = LoginConfig(
        issuer=env.pop("ATTENDANT_ISSUER"),
        client_id=env.pop("ATTENDANT_CLIENT_ID"),
        client_secret=SecretStr(env.pop("ATTENDANT_CLIENT_SECRET")),
        session_secret=SecretStr(env.pop("ATTENDANT_SESSION_SECRET")),
        session_seconds=8 * 60 * 60,
        public_base_url=origin,
        cookie_name="attendant_platforms",
        public_paths=frozenset(),
        signed_out_text="You are signed out of Attendant.",
        session_created_log=None,
        allowed_subject=env.pop("ATTENDANT_ALLOWED_SUBJECT"),
    )
    url = urlsplit(origin)
    if (
        not config.https
        or not url.hostname
        or url.username is not None
        or origin != f"https://{url.netloc}"
        or not config.allowed_subject
        or not config.issuer
        or not config.client_id
        or not config.client_secret.get_secret_value()
        or not config.session_secret.get_secret_value()
    ):
        raise ValueError("Owner login requires an HTTPS origin and a complete owner-bound OIDC configuration")
    return config


@dataclass
class _Session:
    expires_at: float
    key: str = field(default_factory=lambda: secrets.token_urlsafe(32))
    revoked: asyncio.Event = field(default_factory=asyncio.Event)


class OwnerPortal:
    """One active dashboard session. Logout, replacement and expiry close its desktop."""

    def __init__(self, app: FastAPI, config: LoginConfig, dashboard: ASGIApp) -> None:
        self.dashboard = dashboard
        self.origin = config.public_base_url
        self.session: _Session | None = None
        install_login_routes(app, config, on_login=self.login, on_logout=self.logout)

    def login(self, request: Request, response: Response, identity: LoginSession) -> None:
        if self.session:
            self.session.revoked.set()
        self.session = _Session(identity.expires_at)
        response.set_cookie(
            _COOKIE,
            self.session.key,
            max_age=max(0, int(identity.expires_at - time.time())),
            secure=True,
            httponly=True,
            samesite="lax",
        )

    def logout(self, request: Request, response: Response) -> None:
        response.delete_cookie(_COOKIE, secure=True, httponly=True, samesite="lax")
        if self.session and self.current(request) is self.session:
            self.session.revoked.set()
            self.session = None

    def current(self, connection: HTTPConnection) -> _Session | None:
        session = self.session
        key = connection.cookies.get(_COOKIE, "")
        if session and time.time() < session.expires_at and key.isascii() and secrets.compare_digest(key, session.key):
            return session
        return None

    def same_origin(self, connection: HTTPConnection) -> bool:
        return connection.headers.getlist("origin") == [self.origin] and connection.headers.getlist(
            "sec-fetch-site"
        ) in ([], ["same-origin"])

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        connection = HTTPConnection(scope)
        session = self.current(connection)
        if scope["type"] == "websocket":
            if not session or not self.same_origin(connection) or "authorization" in connection.headers:
                await WebSocket(scope, receive, send).close()
                return
            relay = asyncio.ensure_future(self.dashboard(scope, receive, send))
            revoked = asyncio.create_task(session.revoked.wait())
            try:
                await asyncio.wait(
                    (relay, revoked),
                    timeout=max(0, session.expires_at - time.time()),
                    return_when=asyncio.FIRST_COMPLETED,
                )
                if relay.done():
                    await relay
            finally:
                relay.cancel()
                revoked.cancel()
                await asyncio.gather(relay, revoked, return_exceptions=True)
            return

        async def secure(message: Message) -> None:
            if message["type"] == "http.response.start":
                headers = MutableHeaders(scope=message)
                # Only successful, fingerprinted static assets can survive sign-out.
                chunk = scope["path"].startswith("/chunks/") and message["status"] == 200
                headers["Cache-Control"] = "private, max-age=31536000, immutable" if chunk else "no-store"
                headers["Referrer-Policy"] = "same-origin"
                headers["X-Content-Type-Options"] = "nosniff"
                headers["Content-Security-Policy"] = (
                    "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; "
                    f"connect-src 'self' wss://{urlsplit(self.origin).netloc}; "
                    "img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
                )
            await send(message)

        if not session:
            response = (
                RedirectResponse("/auth/login", status_code=303) if scope["path"] == "/" else Response(status_code=401)
            )
            await response(scope, receive, secure)
        elif "authorization" in connection.headers or (
            scope["method"] not in ("GET", "HEAD") and not self.same_origin(connection)
        ):
            await Response(status_code=403)(scope, receive, secure)
        else:
            await self.dashboard(scope, receive, secure)
