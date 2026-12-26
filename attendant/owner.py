"""The public dashboard uses an owner-bound Authentik session, separate from bearer APIs."""

import asyncio
import hmac
import secrets
import sqlite3
import time
from collections.abc import MutableMapping
from contextlib import closing
from dataclasses import dataclass, field
from pathlib import Path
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
_SESSION_SECONDS = 30 * 24 * 60 * 60


@dataclass(frozen=True, kw_only=True)
class OwnerConfig(LoginConfig):
    session_db: Path


def owner_config(origin: str, env: MutableMapping[str, str]) -> OwnerConfig:
    # The browser and desktop subprocesses must not inherit the OIDC secrets.
    config = OwnerConfig(
        session_db=Path(env.pop("ATTENDANT_OWNER_SESSION_DB", "/data/owner-sessions.sqlite3")),
        issuer=env.pop("ATTENDANT_ISSUER"),
        client_id=env.pop("ATTENDANT_CLIENT_ID"),
        client_secret=SecretStr(env.pop("ATTENDANT_CLIENT_SECRET")),
        session_secret=SecretStr(env.pop("ATTENDANT_SESSION_SECRET")),
        # The signed cookie used during the OIDC round trip has its own lifetime.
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
    revoked: asyncio.Event = field(default_factory=asyncio.Event)


class OwnerPortal:
    """One server owns the profile volume. Only login and logout need disk writes."""

    def __init__(self, app: FastAPI, config: OwnerConfig, dashboard: ASGIApp) -> None:
        self.dashboard = dashboard
        self.origin = config.public_base_url
        self.config = config
        # Restore only this owner's unexpired sessions. Keep polling and WebSocket
        # authorization in memory, and publish changes only after SQLite commits.
        if not config.session_db.exists():
            config.session_db.touch(mode=0o600, exist_ok=False)
        with closing(sqlite3.connect(config.session_db)) as db, db:
            db.execute("""
                CREATE TABLE IF NOT EXISTS sessions (
                    digest BLOB PRIMARY KEY NOT NULL, issuer TEXT NOT NULL,
                    subject TEXT NOT NULL, expires_at REAL NOT NULL
                )
            """)
            db.execute(
                "DELETE FROM sessions WHERE expires_at <= ? OR issuer != ? OR subject != ?",
                (time.time(), config.issuer, config.allowed_subject),
            )
            self.sessions = {
                digest: _Session(expiry) for digest, expiry in db.execute("SELECT digest, expires_at FROM sessions")
            }
        install_login_routes(app, config, on_login=self.login, on_logout=self.logout)

    def _digest(self, key: str) -> bytes:
        # Bind the opaque cookie to this deployment. Rotating the session
        # secret invalidates every device without exposing tokens in SQLite.
        return hmac.digest(
            self.config.session_secret.get_secret_value().encode(),
            f"attendant-dashboard\0{self.origin}\0{self.config.client_id}\0{key}".encode(),
            "sha256",
        )

    def _replace(self, request: Request, identity: LoginSession | None) -> str | None:
        old = self._digest(request.cookies.get(_COOKIE, ""))
        now = time.time()
        expiry = now + _SESSION_SECONDS
        key = None
        with closing(sqlite3.connect(self.config.session_db)) as db, db:
            removed = db.execute(
                "DELETE FROM sessions WHERE digest = ? OR expires_at <= ? RETURNING digest", (old, now)
            ).fetchall()
            if identity is not None:
                # Authentik verified the ID token at login. Its expiry does not
                # shorten the fixed lifetime of this independent dashboard session.
                key = secrets.token_urlsafe(32)
                db.execute(
                    "INSERT INTO sessions (digest, issuer, subject, expires_at) VALUES (?, ?, ?, ?)",
                    (self._digest(key), identity.issuer, identity.subject, expiry),
                )
        for (digest,) in removed:
            if session := self.sessions.pop(digest, None):
                session.revoked.set()
        if key is not None:
            self.sessions[self._digest(key)] = _Session(expiry)
        return key

    def login(self, request: Request, response: Response, identity: LoginSession) -> None:
        key = self._replace(request, identity)
        assert key is not None
        response.set_cookie(_COOKIE, key, max_age=_SESSION_SECONDS, secure=True, httponly=True, samesite="lax")

    def logout(self, request: Request, response: Response) -> None:
        self._replace(request, None)
        response.delete_cookie(_COOKIE, secure=True, httponly=True, samesite="lax")

    def current(self, connection: HTTPConnection) -> _Session | None:
        key = connection.cookies.get(_COOKIE)
        if key and (session := self.sessions.get(self._digest(key))) and time.time() < session.expires_at:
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
