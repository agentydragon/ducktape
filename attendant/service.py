"""Run persistent browsers and expose owner-authenticated native CDP WebSockets."""

import argparse
import asyncio
import os
import re
import secrets
from collections.abc import AsyncIterator
from contextlib import ExitStack, asynccontextmanager, suppress
from pathlib import Path

import uvicorn
from playwright.async_api import async_playwright
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest
from starlette.applications import Starlette
from starlette.requests import HTTPConnection, Request
from starlette.responses import JSONResponse, Response
from starlette.routing import Route, WebSocketRoute
from starlette.websockets import WebSocket, WebSocketDisconnect, WebSocketState
from websockets.asyncio.client import ClientConnection, connect
from websockets.exceptions import ConnectionClosed, WebSocketException

from attendant.browser import Profile
from attendant.metrics import Metrics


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


def create_app(names: list[str], state_dir: Path, owner_token: str, *, sandbox: bool) -> Starlette:
    if not re.fullmatch(r"[!-~]{32,}", owner_token):
        raise ValueError("Expected an owner token of at least 32 visible ASCII characters")
    if not names or len(names) != len(set(names)) or any(not re.fullmatch("[a-z][a-z0-9-]{0,62}", n) for n in names):
        raise ValueError("Expected unique profile names matching [a-z][a-z0-9-]{0,62}")
    metrics = Metrics()
    profiles = {name: Profile(name, state_dir / name, metrics) for name in names}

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

    def denial(connection: HTTPConnection) -> int | None:
        headers = connection.headers.getlist("authorization")
        if not headers:
            return 401
        if len(headers) != 1 or not secrets.compare_digest(headers[0].encode(), f"Bearer {owner_token}".encode()):
            return 403
        return None

    async def status(request: Request) -> Response:
        if code := denial(request):
            return Response(status_code=code)
        return JSONResponse(
            {name: {"ready": p.endpoint is not None, "attached": p.attached} for name, p in profiles.items()}
        )

    async def health(request: Request) -> Response:
        return Response(status_code=200 if all(p.endpoint for p in profiles.values()) else 503)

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
        if profile.attached:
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

    return Starlette(
        lifespan=lifespan,
        routes=[
            Route("/healthz", health),
            Route("/profiles", status),
            Route("/metrics", scrape),
            WebSocketRoute("/profiles/{profile}/cdp", tunnel),
        ],
    )


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", action="append", required=True)
    parser.add_argument("--state-dir", type=Path, required=True)
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8080)
    parser.add_argument(
        "--no-sandbox", action="store_true", help="Only for isolated environments without user namespaces"
    )
    args = parser.parse_args()
    app = create_app(args.profile, args.state_dir, os.environ.pop("ATTENDANT_OWNER_TOKEN"), sandbox=not args.no_sandbox)
    uvicorn.run(app, host=args.host, port=args.port, access_log=False)


if __name__ == "__main__":
    main()
