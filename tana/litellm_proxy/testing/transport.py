"""Mock Tana transports and clients shared by the Tana provider tests."""

import json
from collections.abc import AsyncIterator, Callable, Iterator
from contextlib import asynccontextmanager, contextmanager
from typing import Any

import httpx

from tana.litellm_proxy.config import TanaProxyConfig
from tana.litellm_proxy.provider import TanaLiteLLM, TanaProxyClient, _CredentialAwareChatClient


class TanaLiteLLMWithTestClient(TanaLiteLLM):
    def __init__(self, client: _CredentialAwareChatClient) -> None:
        super().__init__()
        self._test_client = client

    def _make_client(self, config: TanaProxyConfig) -> _CredentialAwareChatClient:
        del config
        return self._test_client


def refresh_token_response() -> httpx.Response:
    return httpx.Response(200, json={"id_token": "id-token-1", "refresh_token": "refresh-2", "expires_in": "3600"})


def mock_tana_transport(
    expected_url: str, response: httpx.Response, *, expected_authorization: str | None = None
) -> tuple[httpx.MockTransport, list[httpx.Request], list[dict[str, Any]]]:
    seen_requests: list[httpx.Request] = []
    seen_bodies: list[dict[str, Any]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        seen_requests.append(request)
        if request.url.host == "securetoken.googleapis.com":
            return refresh_token_response()
        assert request.url == expected_url
        if expected_authorization is not None:
            assert request.headers["authorization"] == expected_authorization
        seen_bodies.append(json.loads(request.content.decode("utf-8")))
        return response

    return httpx.MockTransport(handler), seen_requests, seen_bodies


def upstream_error_handler(status: int) -> Callable[[httpx.Request], httpx.Response]:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.host == "securetoken.googleapis.com":
            return refresh_token_response()
        return httpx.Response(status, json={"error": f"upstream returned {status}"})

    return handler


@asynccontextmanager
async def tana_client(transport: httpx.MockTransport) -> AsyncIterator[TanaProxyClient]:
    async with httpx.AsyncClient(transport=transport) as http:
        yield TanaProxyClient(TanaProxyConfig(refresh_token="refresh-1"), http_client=http)


@contextmanager
def tana_sync_client(transport: httpx.MockTransport) -> Iterator[TanaProxyClient]:
    with httpx.Client(transport=transport) as http:
        yield TanaProxyClient(TanaProxyConfig(refresh_token="refresh-1"), sync_http_client=http)
