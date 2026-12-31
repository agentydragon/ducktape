"""Typed fixture endpoint for the OpenAI Responses wire API."""

from __future__ import annotations

import asyncio
import hashlib
import json
from collections.abc import AsyncIterator, Mapping, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass
from typing import Any

from aiohttp import WSMsgType, web

from agentplane.env.native.codex.testing.requests import ResponseCreate, ResponsesRequest
from agentplane.env.native.testing.model_endpoint import EventStream, ModelEndpoint, ModelExchange

CATALOG_PATH = "/agentplane/codex/models"


@dataclass(frozen=True)
class _Catalog:
    body: bytes
    etag: str


@dataclass(frozen=True)
class SocketCall:
    """One `response.create` frame on a Responses WebSocket; its reply is a stream of JSON text frames."""

    request: ResponseCreate
    socket: int
    _connection: web.WebSocketResponse

    async def send(self, stream: EventStream) -> None:
        for event in stream.events:
            await self._connection.send_str(event.data.decode().removeprefix("data: ").strip())


class OpenAIResponses(ModelEndpoint[ResponsesRequest]):
    """Scripted OpenAI Responses endpoint; no HTTP request objects escape it.

    Like LLM ingress, it answers `CATALOG_PATH` with the catalog given to `serve_catalog` (404 until
    then) and stamps that catalog's `ETag` on every Responses reply as `X-Models-Etag`. It also accepts
    OpenAI's Responses WebSocket mode on `GET /v1/responses`: `socket_handshakes` records each handshake's
    headers and `await_next_socket_call` yields each frame, numbered by the socket it arrived on.
    """

    def __init__(self) -> None:
        super().__init__()
        self._catalog: _Catalog | None = None
        self._catalog_status = 200
        self.catalog_authorizations: list[str | None] = []
        self.socket_handshakes: list[Mapping[str, str]] = []
        self._socket_calls: asyncio.Queue[SocketCall] = asyncio.Queue()

    def serve_catalog(self, models: Sequence[Mapping[str, Any]], *, status: int = 200) -> None:
        """Replace the served catalog; with a `status` other than 200, catalog requests fail with it."""
        body = json.dumps({"models": list(models)}).encode()
        self._catalog = _Catalog(body=body, etag=f'"{hashlib.sha256(body).hexdigest()[:16]}"')
        self._catalog_status = status

    def _add_routes(self, app: web.Application) -> None:
        super()._add_routes(app)
        app.router.add_get(CATALOG_PATH, self._catalog_response)
        app.router.add_get("/v1/responses", self.serve_socket)

    @property
    def catalog_url(self) -> str:
        return f"{self.origin}{CATALOG_PATH}"

    def _response_headers(self) -> Mapping[str, str]:
        return {} if self._catalog is None else {"X-Models-Etag": self._catalog.etag}

    async def _catalog_response(self, request: web.Request) -> web.Response:
        self.catalog_authorizations.append(request.headers.get("Authorization"))
        if self._catalog is None:
            return web.json_response({"error": "no Codex model catalog is configured"}, status=404)
        if self._catalog_status != 200:
            return web.json_response({"error": "catalog unavailable"}, status=self._catalog_status)
        return web.Response(
            body=self._catalog.body, content_type="application/json", headers={"ETag": self._catalog.etag}
        )

    async def serve_socket(self, request: web.Request) -> web.WebSocketResponse:
        """Accept one Responses WebSocket; a router that never starts this endpoint calls it directly."""
        socket = len(self.socket_handshakes)
        self.socket_handshakes.append(dict(request.headers))
        connection = web.WebSocketResponse()
        await connection.prepare(request)
        async for message in connection:
            if message.type is not WSMsgType.TEXT:
                raise AssertionError(f"Codex sent a non-text Responses WebSocket frame: {message.type=}")
            await self._socket_calls.put(
                SocketCall(ResponseCreate.model_validate_json(message.data), socket=socket, _connection=connection)
            )
        return connection

    async def await_next_socket_call(self) -> SocketCall:
        return await self._socket_calls.get()

    def _parse_request(self, value: Any) -> ResponsesRequest:
        return ResponsesRequest.model_validate(value)

    async def __aenter__(self) -> OpenAIResponses:
        await self.start()
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.stop()

    async def await_next_request(self) -> ModelExchange[ResponsesRequest]:
        return await self._next_exchange()

    @asynccontextmanager
    async def await_parent_and_child(
        self, parent_thread_id: str
    ) -> AsyncIterator[tuple[ModelExchange[ResponsesRequest], ModelExchange[ResponsesRequest]]]:
        """Hold the next two requests open as (parent, child), told apart by `client_metadata.thread_id`;
        arrival order does not say which is which."""
        async with await self.await_next_request() as first, await self.await_next_request() as second:
            yield (first, second) if first.request.client_metadata.thread_id == parent_thread_id else (second, first)
