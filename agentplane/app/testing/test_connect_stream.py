"""Tests for the small Connect stream transport used by App integration tests."""

from __future__ import annotations

import json
import struct
from collections.abc import Mapping

import httpx
import pytest
import pytest_bazel

from agentplane.app.testing.connect import procedure
from agentplane.app.testing.connect_stream import ConnectStreamError, results, rpc_stream


def _frame(message: Mapping[str, object], flags: int = 0) -> bytes:
    payload = json.dumps(message, separators=(",", ":")).encode()
    return bytes([flags]) + struct.pack(">I", len(payload)) + payload


class _Chunks(httpx.AsyncByteStream):
    def __init__(self, data: bytes) -> None:
        self._data = data

    async def __aiter__(self):
        for offset in range(0, len(self._data), 3):
            yield self._data[offset : offset + 3]


async def test_connect_stream_frames_requests_data_and_end_errors() -> None:
    requests: list[httpx.Request] = []
    data = {"snapshot": {"environments": [{"uid": "test"}]}}

    async def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return httpx.Response(
            200,
            headers={"content-type": "application/connect+json"},
            stream=_Chunks(_frame(data) + _frame({"metadata": {}}, flags=2)),
        )

    async with (
        httpx.AsyncClient(transport=httpx.MockTransport(handler), base_url="https://app.test") as client,
        rpc_stream(client, "environments", "WatchEnvironments", {"limit": 1}) as response,
    ):
        assert [item async for item in results(response)] == [data]

    request = requests[0]
    assert request.url.path == procedure("environments", "WatchEnvironments")
    assert request.headers["Connect-Protocol-Version"] == "1"
    assert request.headers["Content-Type"] == "application/connect+json"
    assert request.headers["Accept"] == "application/connect+json"
    assert request.content == _frame({"limit": 1})

    async def error_handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200, stream=_Chunks(_frame({"error": {"code": "unavailable", "message": "retry"}}, flags=2))
        )

    async with (
        httpx.AsyncClient(transport=httpx.MockTransport(error_handler), base_url="https://app.test") as client,
        rpc_stream(client, "environments", "WatchEnvironments") as response,
    ):
        with pytest.raises(ConnectStreamError, match="retry") as error:
            _ = [item async for item in results(response)]
        assert error.value.code == "unavailable"


async def test_connect_stream_rejects_eof_without_end_frame() -> None:
    async def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, stream=_Chunks(_frame({"snapshot": {}})))

    async with (
        httpx.AsyncClient(transport=httpx.MockTransport(handler), base_url="https://app.test") as client,
        rpc_stream(client, "environments", "WatchEnvironments") as response,
    ):
        with pytest.raises(ValueError, match="missing EndStream"):
            _ = [item async for item in results(response)]


if __name__ == "__main__":
    pytest_bazel.main()
