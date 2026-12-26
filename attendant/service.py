"""Run persistent browsers and serve the owner dashboard and authenticated read proxy."""

import argparse
import asyncio
import html
import json
import os
import re
import secrets
import time
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager, suppress
from pathlib import Path

import uvicorn
from fastapi import FastAPI
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest
from pydantic import Base64Bytes, BaseModel, Field, ValidationError
from python.runfiles import Runfiles
from starlette.applications import Starlette
from starlette.middleware.gzip import GZipMiddleware
from starlette.requests import HTTPConnection, Request
from starlette.responses import HTMLResponse, JSONResponse, Response
from starlette.routing import Mount, Route, Router, WebSocketRoute
from starlette.websockets import WebSocket, WebSocketDisconnect

from attendant.browser import Browser, Profile
from attendant.config import Config, load_config
from attendant.connection import Connection
from attendant.desktop import serve_desktop
from attendant.metrics import Metrics
from attendant.owner import OwnerConfig, OwnerPortal, owner_config
from attendant.webauthn import extension
from util.vite_bundle_files import ViteBundleFiles


class ReadResult(BaseModel):
    status: int = Field(strict=True, ge=200, le=599)
    content_type: str | None = Field(pattern=r"^[\x20-\x7e]+$")
    body: Base64Bytes


def create_app(
    config: Config,
    state_dir: Path,
    owner_token: str,
    *,
    sandbox: bool,
    fetch_token: str | None = None,
    oidc: OwnerConfig | None = None,
) -> Starlette:
    if not re.fullmatch(r"[!-~]{32,}", owner_token):
        raise ValueError("Expected an owner token of at least 32 visible ASCII characters")
    metrics = Metrics()
    profiles = {name: Profile(name, state_dir / name, metrics) for name in config.profiles}

    browser = Browser(state_dir, profiles, metrics)
    if fetch_token is not None and (fetch_token == owner_token or not re.fullmatch(r"[!-~]{32,}", fetch_token)):
        raise ValueError("Expected a distinct fetch token of at least 32 visible ASCII characters")
    read_locks = {name: asyncio.Lock() for name in profiles}
    connections = {}
    for name, cfg in config.connections.items():
        profile = profiles[cfg.profile]
        connection = Connection(
            name, cfg, config.providers[cfg.provider], profile.preferences, profile.preference_path, profile.keys
        )
        profile.connections[name] = connections[name] = connection
        metrics.ready.labels(profile.name, name).set_function(connection.is_ready)

    @asynccontextmanager
    async def lifespan(app: Starlette) -> AsyncIterator[None]:
        with browser.claim():
            async with asyncio.TaskGroup() as group:
                worker = group.create_task(browser.supervise(sandbox=sandbox))
                try:
                    yield
                finally:
                    worker.cancel()

    def denial(connection: HTTPConnection, token: str = owner_token) -> int | None:
        headers = connection.headers.getlist("authorization")
        if not headers:
            return 401
        if len(headers) != 1 or not secrets.compare_digest(headers[0].encode(), f"Bearer {token}".encode()):
            return 403
        return None

    def bearer(handler: Callable[[Request], Awaitable[Response]]) -> Callable[[Request], Awaitable[Response]]:
        async def authorized(request: Request) -> Response:
            if code := denial(request):
                return Response(status_code=code)
            return await handler(request)

        return authorized

    def browser_status() -> dict[str, bool]:
        return {"ready": browser.ready, "running": browser.running, "viewing": browser.viewing}

    async def browser_info(request: Request) -> Response:
        return JSONResponse(browser_status())

    def profile_status() -> dict[str, dict[str, bool | str | int | None]]:
        return {
            name: {
                "controllerConnected": p.keys.connected.is_set(),
                "userScriptsAllowed": p.keys.scripts_allowed,
                "resetting": p.preferences.reset_pending and not p.reset_failed,
                "resetFailed": p.reset_failed,
                "paused": p.preferences.paused,
                "busy": p.busy,
            }
            for name, p in profiles.items()
        }

    def connection_status() -> dict[str, dict[str, object]]:
        result = {name: c.status() for name, c in connections.items()}
        for name, c in connections.items():
            if c.enabled and not browser.running:
                result[name]["state"] = "stopped"
        return result

    async def status(request: Request) -> Response:
        return JSONResponse(profile_status())

    async def connections_status(request: Request) -> Response:
        return JSONResponse(connection_status())

    async def profile_action(request: Request) -> Response:
        profile = profiles.get(request.path_params["profile"])
        if profile is None:
            return Response(status_code=404)
        action = request.path_params["action"]
        if action == "reset":
            return Response(status_code=202 if browser.change(action, profile) else 409)
        if profile.preferences.reset_pending:
            return Response(status_code=409)
        if action in ("pause", "resume"):
            pending = profile.preferences.model_copy()
            pending.paused = action == "pause"
            pending.save(profile.preference_path)
            profile.preferences.paused = pending.paused
        elif action in ("window", "settings"):
            if not browser.ready:
                return Response(status_code=503)
            try:
                await profile.keys.request(action)
            except ConnectionError, TimeoutError:
                return Response(status_code=503)
        else:
            return Response(status_code=404)
        return Response(status_code=204)

    async def browser_action(request: Request) -> Response:
        action = request.path_params["action"]
        if action in ("start", "stop"):
            return Response(status_code=202 if browser.change(action) else 409)
        if action != "desktop":
            return Response(status_code=404)
        if not browser.ready:
            return Response(status_code=503)
        if browser.viewing or browser.ticket:
            return Response(status_code=409)
        ticket = secrets.token_urlsafe(32)
        browser.reserve_desktop(ticket)
        return JSONResponse({"ticket": ticket}, headers={"Cache-Control": "no-store"})

    async def desktop(client: WebSocket) -> None:
        if not browser.ticket or not browser.display or browser.viewing:
            return await client.close()
        ticket, expiry = browser.ticket
        if time.monotonic() >= expiry or ticket not in client.scope["subprotocols"]:
            return await client.close()
        browser.attach_desktop()
        finished = False
        display = browser.display
        try:
            await client.accept(subprotocol=ticket)
            finished = await serve_desktop(client, display, [p.keys for p in profiles.values()], config.desktop_timeout)
        finally:
            browser.detach_desktop(finished=finished)
            with suppress(WebSocketDisconnect):
                await client.close()

    async def dispatch(connection: Connection, path: str) -> Response:
        profile = profiles[connection.config.profile]

        def fail(error: str, status: int) -> Response:
            metrics.calls.labels(profile.name, connection.name, error).inc()
            return JSONResponse({"error": error}, status_code=status)

        if not browser.running or profile.preferences.reset_pending or browser.changed.is_set():
            return fail("not_ready", 409)
        if profile.preferences.paused:
            return fail("paused", 409)
        if profile.busy:
            return fail("busy", 409)
        profile.busy = True
        try:
            result = await connection.read(path)
            if "error" in result:
                error = result["error"]
                return fail(error, 409 if error in ("session_changed", "not_ready") else 502)
            headers = {"Cache-Control": "no-store"}
            try:
                upstream = ReadResult.model_validate_json(result["json"])
            except ValidationError:
                return fail("invalid_result", 502)
            if upstream.content_type:
                headers["Content-Type"] = upstream.content_type
            response = Response(upstream.body, status_code=upstream.status, headers=headers)
            outcome = "upstream_error" if response.status_code >= 400 else "ok"
            metrics.calls.labels(profile.name, connection.name, outcome).inc()
            return response
        finally:
            profile.busy = False

    async def read(request: Request) -> Response:
        if fetch_token is None:
            return Response(status_code=404)
        if code := denial(request, fetch_token):
            return Response(status_code=code)
        name, path = request.path_params["name"], request.path_params["path"]
        connection = connections.get(name)
        if connection is None:
            return Response(status_code=404)
        if request.method != "GET" or b"%" in request.scope.get("raw_path", b""):
            return Response(status_code=403)
        # Keep paths unambiguous across the external authorization proxy and Chrome.
        if not all(re.fullmatch(r"[a-zA-Z0-9_.~-]+", part) and part not in (".", "..") for part in path.split("/")):
            return Response(status_code=403)
        target = "/" + path
        if query := request.scope["query_string"]:
            # Keep encoded cursors, repeated keys and ordering intact. Reject
            # fragments and characters that Chrome would strip or re-encode.
            if not connection.config.allow_query or not re.fullmatch(rb"[a-zA-Z0-9_.~!$&()*+,;=:@/?%-]+", query):
                return Response(status_code=403)
            target += "?" + query.decode("ascii")
        async with read_locks[connection.config.profile]:
            return await dispatch(connection, target)

    async def connection_action(request: Request) -> Response:
        action = request.path_params["action"]
        connection = connections.get(request.path_params["name"])
        if connection is None:
            return Response(status_code=404)
        profile = profiles[connection.config.profile]
        if profile.preferences.reset_pending:
            return Response(status_code=409)
        if action in ("enable", "disable", "retry"):
            connection.control_provider(action)
            profile.reconcile_tabs()
        elif action in ("login", "focus"):
            if not browser.ready:
                return Response(status_code=503)
            try:
                if action == "login":
                    await profile.keys.request("window", provider=connection.config.provider)
                else:
                    await profile.keys.request("focus", name=connection.name)
            except ConnectionError, TimeoutError:
                return Response(status_code=503)
        else:
            return Response(status_code=404)
        return Response(status_code=204)

    async def health(request: Request) -> Response:
        return Response(
            status_code=200
            if browser.ready or not browser.running or any(p.preferences.reset_pending for p in profiles.values())
            else 503
        )

    async def scrape(request: Request) -> Response:
        return Response(generate_latest(metrics.registry), headers={"Content-Type": CONTENT_TYPE_LATEST})

    app = FastAPI(
        lifespan=lifespan,
        openapi_url=None,
        docs_url=None,
        redoc_url=None,
        routes=[
            Route("/healthz", health),
            Route("/proxy/{name}/{path:path}", read),
            Route("/metrics", scrape),
            Route("/profiles", bearer(status)),
            Route("/connections", bearer(connections_status)),
            Route("/connections/{name}/{action}", bearer(connection_action), methods=["POST"]),
            Route("/profiles/{profile}/{action}", bearer(profile_action), methods=["POST"]),
            Route("/browser", bearer(browser_info)),
            Route("/browser/{action}", bearer(browser_action), methods=["POST"]),
            WebSocketRoute("/browser/desktop", desktop),
        ],
    )
    directory = Path(str(Runfiles.CreateOrRaise().root() / "ducktape/attendant/ui/dist"))
    files = GZipMiddleware(ViteBundleFiles(directory=directory, html=True), compresslevel=5)
    if oidc is None:
        app.mount("/", files)
    else:
        # The owner already authenticated to load this page. Include the first
        # snapshot in that response so sign-in never waits for a separate fetch.
        template = (directory / "index.html").read_text()
        marker = 'data-dashboard="null"'
        if template.count(marker) != 1:
            raise ValueError("Missing dashboard placeholder in Attendant bundle")

        async def index(request: Request) -> Response:
            snapshot = json.dumps(
                {"browser": browser_status(), "profiles": profile_status(), "connections": connection_status()}
            )
            return HTMLResponse(template.replace(marker, f'data-dashboard="{html.escape(snapshot)}"'))

        dashboard = Router(
            routes=[
                Route("/", index),
                Route("/owner/profiles", status),
                Route("/owner/connections", connections_status),
                Route("/owner/connections/{name}/{action}", connection_action, methods=["POST"]),
                Route("/owner/profiles/{profile}/{action}", profile_action, methods=["POST"]),
                Route("/owner/browser", browser_info),
                Route("/owner/browser/{action}", browser_action, methods=["POST"]),
                WebSocketRoute("/owner/browser/desktop", desktop),
                Mount("/", files),
            ]
        )
        app.mount("/", OwnerPortal(app, oidc, dashboard))
    return app


def _token(path: Path) -> str:
    return path.read_text(encoding="ascii").removesuffix("\n")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--owner-origin", help="Enable Authentik for the dashboard at this HTTPS origin")
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--owner-token-file", type=Path, required=True)
    parser.add_argument("--fetch-token-file", type=Path)
    parser.add_argument("--state-dir", type=Path, required=True)
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8080)
    parser.add_argument(
        "--no-sandbox", action="store_true", help="Only for isolated environments without user namespaces"
    )
    args = parser.parse_args()
    config = load_config(args.config)
    app = create_app(
        config,
        args.state_dir,
        _token(args.owner_token_file),
        sandbox=not args.no_sandbox,
        oidc=owner_config(args.owner_origin, os.environ) if args.owner_origin else None,
        fetch_token=_token(args.fetch_token_file) if args.fetch_token_file else None,
    )
    asyncio.run(extension.install(config, args.state_dir, sandbox=not args.no_sandbox))
    uvicorn.run(app, host=args.host, port=args.port, access_log=False)


if __name__ == "__main__":
    main()
