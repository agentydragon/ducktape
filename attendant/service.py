"""Run persistent browsers and expose owner-authenticated native CDP WebSockets."""

import argparse
import asyncio
import html
import json
import os
import re
import secrets
import time
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import ExitStack, asynccontextmanager, suppress
from pathlib import Path

import uvicorn
from fastapi import FastAPI
from playwright.async_api import async_playwright
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest
from pydantic import Base64Bytes, BaseModel, Field, JsonValue, TypeAdapter, ValidationError
from python.runfiles import Runfiles
from starlette.applications import Starlette
from starlette.middleware.gzip import GZipMiddleware
from starlette.requests import HTTPConnection, Request
from starlette.responses import HTMLResponse, JSONResponse, Response
from starlette.routing import Mount, Route, Router, WebSocketRoute
from starlette.websockets import WebSocket, WebSocketDisconnect, WebSocketState
from websockets.asyncio.client import ClientConnection, connect
from websockets.exceptions import ConnectionClosed, WebSocketException

from attendant.browser import Profile
from attendant.config import NAME, ConnectionConfig, load_connections
from attendant.connection import Connection
from attendant.desktop import serve_desktop
from attendant.metrics import Metrics
from attendant.owner import OwnerPortal, owner_config
from util.oidc_login import LoginConfig
from util.vite_bundle_files import ViteBundleFiles


async def _relay(client: WebSocket, chrome: ClientConnection, profile: Profile) -> None:
    sent = profile.metrics.traffic.labels(profile.name, "to_browser")
    received = profile.metrics.traffic.labels(profile.name, "from_browser")

    async def inbound() -> None:
        while True:
            frame = await client.receive()
            if frame["type"] == "websocket.disconnect":
                return
            message = frame.get("text")
            if message is None:
                await client.close(code=1003)
                return
            await chrome.send(message)
            sent.inc(len(message.encode()))

    async def outbound() -> None:
        async for message in chrome:
            assert isinstance(message, str)
            await client.send_text(message)
            received.inc(len(message.encode()))

    try:
        async with asyncio.TaskGroup() as group:
            tasks = [group.create_task(inbound()), group.create_task(outbound())]
            _, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
            for task in pending:
                task.cancel()
    except* WebSocketDisconnect, ConnectionClosed:
        pass


class Evaluation(BaseModel):
    function: str = Field(min_length=1)
    args: JsonValue = None


class ReadResult(BaseModel):
    status: int = Field(strict=True, ge=200, le=599)
    content_type: str | None = Field(pattern=r"^[\x20-\x7e]+$")
    body: Base64Bytes


def create_app(
    names: list[str],
    state_dir: Path,
    owner_token: str,
    *,
    sandbox: bool,
    configs: dict[str, ConnectionConfig] | None = None,
    evaluation_token: str | None = None,
    read_token: str | None = None,
    read_paths: dict[str, list[str]] | None = None,
    oidc: LoginConfig | None = None,
) -> Starlette:
    if not re.fullmatch(r"[!-~]{32,}", owner_token):
        raise ValueError("Expected an owner token of at least 32 visible ASCII characters")
    if not names or len(names) != len(set(names)) or any(not NAME.fullmatch(n) for n in names):
        raise ValueError("Expected unique profile names matching [a-z][a-z0-9-]{0,62}")
    metrics = Metrics()
    profiles = {name: Profile(name, state_dir / name, metrics) for name in names}

    if evaluation_token is not None and (
        evaluation_token == owner_token or not re.fullmatch(r"[!-~]{32,}", evaluation_token)
    ):
        raise ValueError("Expected a distinct evaluation token of at least 32 visible ASCII characters")
    if read_token is not None and (
        read_token in (owner_token, evaluation_token) or not re.fullmatch(r"[!-~]{32,}", read_token)
    ):
        raise ValueError("Expected a distinct read token of at least 32 visible ASCII characters")
    allowed = {name: [re.compile(pattern) for pattern in paths] for name, paths in (read_paths or {}).items()}
    # Queue concurrent reads per profile, keeping arbitrary evaluations non-queueing.
    read_locks = {name: asyncio.Lock() for name in profiles}
    connections = {}
    for name, cfg in (configs or {}).items():
        if not NAME.fullmatch(name) or cfg.profile not in profiles:
            raise ValueError(f"Invalid connection or profile for {name}")
        profile = profiles[cfg.profile]
        connection = Connection(name, cfg, profile.preferences, profile.preference_path)
        profile.connections[name] = connections[name] = connection
        metrics.ready.labels(profile.name, name).set_function(connection.is_ready)

    @asynccontextmanager
    async def lifespan(app: Starlette) -> AsyncIterator[None]:
        # Fail startup before launching any browser if another writer owns a profile.
        with ExitStack() as claims:
            for profile in profiles.values():
                claims.enter_context(profile.claim())
            async with async_playwright() as playwright, asyncio.TaskGroup() as group:
                workers = [group.create_task(p.supervise(playwright, sandbox=sandbox)) for p in profiles.values()]
                try:
                    yield
                finally:
                    for worker in workers:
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

    def profile_status() -> dict[str, dict[str, bool | str | int | None]]:
        return {
            name: {
                "ready": p.ready,
                "manualLogin": p.preferences.manual_login,
                "resumeIn": p.resume_in,
                "attached": p.attached,
                "viewing": p.viewing,
                "paused": p.preferences.paused,
                "busy": p.busy,
            }
            for name, p in profiles.items()
        }

    def connection_status() -> dict[str, dict[str, object]]:
        return {name: c.status() for name, c in connections.items()}

    async def status(request: Request) -> Response:
        return JSONResponse(profile_status())

    async def connections_status(request: Request) -> Response:
        return JSONResponse(connection_status())

    async def profile_action(request: Request) -> Response:
        profile = profiles.get(request.path_params["profile"])
        if profile is None:
            return Response(status_code=404)
        action = request.path_params["action"]
        if action in ("pause", "resume"):
            profile.preferences.paused = action == "pause"
            profile.preferences.save(profile.preference_path)
        elif profile.restarting:
            return Response(status_code=409)
        elif action == "window":
            if not profile.browser:
                return Response(status_code=503)
            await profile.window("about:blank")
        elif action == "desktop":
            if not profile.display:
                return Response(status_code=503)
            if profile.viewing:
                return Response(status_code=409)
            ticket = secrets.token_urlsafe(32)
            profile.ticket = ticket, time.monotonic() + 20
            return JSONResponse({"ticket": ticket}, headers={"Cache-Control": "no-store"})
        else:
            return Response(status_code=404)
        return Response(status_code=204)

    async def desktop(client: WebSocket) -> None:
        profile = profiles.get(client.path_params["profile"])
        if not profile or not profile.ticket or not profile.display or profile.viewing:
            return await client.close()
        ticket, expiry = profile.ticket
        if time.monotonic() >= expiry or ticket not in client.scope["subprotocols"]:
            return await client.close()
        profile.ticket = None
        profile.set_viewing(True)
        display = profile.display
        try:
            await client.accept(subprotocol=ticket)
            await serve_desktop(client, display)
        finally:
            profile.set_viewing(False)
            with suppress(WebSocketDisconnect):
                await client.close()

    async def evaluate(request: Request, connection: Connection, *, read_path: str | None = None) -> Response:
        profile = profiles[connection.config.profile]

        def fail(error: str, status: int) -> Response:
            metrics.calls.labels(profile.name, connection.name, error).inc()
            return JSONResponse({"error": error}, status_code=status)

        if read_path is None:
            try:
                body = bytearray()
                async for chunk in request.stream():
                    if len(body) + len(chunk) > 1024 * 1024:
                        return fail("request_too_large", 413)
                    body.extend(chunk)
                call = Evaluation.model_validate_json(body)
            except ValidationError:
                return fail("invalid_request", 400)
        if profile.restarting or profile.preferences.manual_login is not None:
            return fail("manual_login", 409)
        if profile.preferences.paused:
            return fail("paused", 409)
        if profile.busy:
            return fail("busy", 409)
        profile.busy = True
        try:
            if read_path is not None:
                result = await connection.read(read_path)
            else:
                result = await connection.evaluate(call.function, call.args)
            if "error" in result:
                error = result["error"]
                return fail(error, 409 if error in ("session_changed", "not_ready") else 502)
            headers = {"Cache-Control": "no-store"}
            if read_path is not None:
                try:
                    upstream = ReadResult.model_validate_json(result["json"])
                except ValidationError:
                    return fail("invalid_result", 502)
                if upstream.content_type:
                    headers["Content-Type"] = upstream.content_type
                response = Response(upstream.body, status_code=upstream.status, headers=headers)
            else:
                response = Response(result["json"], media_type="application/json", headers=headers)
            outcome = "upstream_error" if response.status_code >= 400 else "ok"
            metrics.calls.labels(profile.name, connection.name, outcome).inc()
            return response
        finally:
            profile.busy = False

    async def evaluation(request: Request) -> Response:
        if code := denial(request, evaluation_token or owner_token):
            return Response(status_code=code)
        connection = connections.get(request.path_params["name"])
        if connection is None:
            return Response(status_code=404)
        return await evaluate(request, connection)

    async def read(request: Request) -> Response:
        if read_token is None:
            return Response(status_code=404)
        if code := denial(request, read_token):
            return Response(status_code=code)
        name, path = request.path_params["name"], request.path_params["path"]
        connection = connections.get(name)
        if connection is None:
            return Response(status_code=404)
        if request.method != "GET" or request.scope["query_string"] or b"%" in request.scope.get("raw_path", b""):
            return Response(status_code=403)
        # Only simple path segments. Reject URL syntax and normalization before
        # comparing with the configured patterns for this connection.
        if not all(re.fullmatch(r"[a-zA-Z0-9_.~-]+", part) and part not in (".", "..") for part in path.split("/")):
            return Response(status_code=403)
        target = "/" + path
        if not any(pattern.fullmatch(target) for pattern in allowed.get(name, [])):
            return Response(status_code=403)
        async with read_locks[connection.config.profile]:
            return await evaluate(request, connection, read_path=target)

    async def connection_action(request: Request) -> Response:
        action = request.path_params["action"]
        connection = connections.get(request.path_params["name"])
        if connection is None:
            return Response(status_code=404)
        profile = profiles[connection.config.profile]
        if action == "manual-login":
            return Response(status_code=202 if profile.switch_login(connection.name) else 409)
        if profile.restarting or profile.preferences.manual_login is not None:
            return Response(status_code=409)
        if action in ("enable", "disable", "retry"):
            await connection.control_provider(action)
        elif action == "login" and profile.browser:
            await profile.window(str(connection.config.login_url or connection.config.url))
        elif action == "focus" and connection.page:
            await connection.page.bring_to_front()
        elif action in ("login", "focus"):
            return Response(status_code=503)
        else:
            return Response(status_code=404)
        return Response(status_code=204)

    async def health(request: Request) -> Response:
        return Response(status_code=200 if all(p.ready for p in profiles.values()) else 503)

    async def scrape(request: Request) -> Response:
        return Response(generate_latest(metrics.registry), headers={"Content-Type": CONTENT_TYPE_LATEST})

    async def tunnel(client: WebSocket) -> None:
        profile = profiles.get(client.path_params["profile"])

        async def reject(code: int) -> None:
            metrics.attempts.labels(profile.name if profile else "_unknown", str(code)).inc()
            await client.send_denial_response(Response(status_code=code))

        if code := denial(client):
            return await reject(code)
        if profile is None:
            return await reject(404)
        if profile.attached or profile.restarting or profile.preferences.manual_login is not None:
            return await reject(409)
        endpoint = profile.endpoint
        if endpoint is None:
            return await reject(503)
        profile.attached = True
        try:
            async with connect(endpoint, proxy=None, max_size=None, open_timeout=5, close_timeout=2) as chrome:
                if profile.endpoint != endpoint:
                    return await reject(503)
                await client.accept()
                metrics.attempts.labels(profile.name, "101").inc()
                with metrics.active.labels(profile.name).track_inprogress():
                    await _relay(client, chrome, profile)
        except WebSocketException, OSError:
            if client.application_state == WebSocketState.CONNECTING:
                await reject(503)
        finally:
            profile.attached = False
            if client.application_state == WebSocketState.CONNECTED:
                with suppress(WebSocketDisconnect):
                    await client.close()

    # Only the explicit interactive routes below are shared with the browser.
    # Evaluation and CDP remain exclusively on the private bearer API.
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
            Route("/connections/{name}/evaluate", evaluation, methods=["POST"]),
            Route("/connections/{name}/{action}", bearer(connection_action), methods=["POST"]),
            Route("/profiles/{profile}/{action}", bearer(profile_action), methods=["POST"]),
            WebSocketRoute("/profiles/{profile}/desktop", desktop),
            WebSocketRoute("/profiles/{profile}/cdp", tunnel),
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
            snapshot = json.dumps({"profiles": profile_status(), "connections": connection_status()})
            return HTMLResponse(template.replace(marker, f'data-dashboard="{html.escape(snapshot)}"'))

        dashboard = Router(
            routes=[
                Route("/", index),
                Route("/owner/profiles", status),
                Route("/owner/connections", connections_status),
                Route("/owner/connections/{name}/{action}", connection_action, methods=["POST"]),
                Route("/owner/profiles/{profile}/{action}", profile_action, methods=["POST"]),
                WebSocketRoute("/owner/profiles/{profile}/desktop", desktop),
                Mount("/", files),
            ]
        )
        app.mount("/", OwnerPortal(app, oidc, dashboard))
    return app


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--owner-origin", help="Enable Authentik for the dashboard at this HTTPS origin")
    parser.add_argument("--connections", type=Path)
    parser.add_argument("--profile", action="append", required=True)
    parser.add_argument("--state-dir", type=Path, required=True)
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8080)
    parser.add_argument(
        "--no-sandbox", action="store_true", help="Only for isolated environments without user namespaces"
    )
    args = parser.parse_args()
    app = create_app(
        args.profile,
        args.state_dir,
        os.environ.pop("ATTENDANT_OWNER_TOKEN"),
        sandbox=not args.no_sandbox,
        oidc=owner_config(args.owner_origin, os.environ) if args.owner_origin else None,
        configs=load_connections(args.connections) if args.connections else None,
        evaluation_token=os.environ.pop("ATTENDANT_EVALUATION_TOKEN", None),
        read_token=os.environ.pop("ATTENDANT_READ_TOKEN", None),
        read_paths=TypeAdapter(dict[str, list[str]]).validate_json(os.environ.pop("ATTENDANT_READ_PATHS", "{}")),
    )
    uvicorn.run(app, host=args.host, port=args.port, access_log=False)


if __name__ == "__main__":
    main()
