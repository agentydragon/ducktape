"""Model selection, streaming and switch safety with loopback HTTP backends."""

import asyncio
from unittest.mock import AsyncMock, Mock

import pytest
import pytest_bazel
from aiohttp import ClientSession, web
from aiohttp.test_utils import TestClient, TestServer

from cluster.cdk8s.ollama import gpu_router

_CHAT = "/v1/chat/completions"


async def test_stream_holds_gpu_pair(monkeypatch: pytest.MonkeyPatch) -> None:
    events: list[str] = []
    release = asyncio.Event()

    async def tabby(request: web.Request) -> web.Response:
        events.append(request.path)
        if request.path == "/v1/status":
            return web.json_response({"jobs": [], "model": "stock"})
        if request.path == _CHAT:
            assert (await request.json())["model"] == "stock"
        return web.Response(text="ok")

    async def llama(request: web.Request) -> web.StreamResponse:
        if request.path == "/health":
            return web.Response()
        assert await request.json() == {"model": "qwen4", "top_k": 20, "stream": True}
        stream = web.StreamResponse(headers={"Content-Type": "text/event-stream"})
        await stream.prepare(request)
        await stream.write(b"data: first\n\n")
        await release.wait()
        await stream.write(b"data: [DONE]\n\n")
        events.append("done")
        return stream

    process = Mock(returncode=None, wait=AsyncMock(), terminate=lambda: events.append("terminate"))
    spawn = AsyncMock(return_value=process)
    monkeypatch.setattr(asyncio, "create_subprocess_exec", spawn)
    tabby_app, llama_app = web.Application(), web.Application()
    tabby_app.router.add_route("*", "/{path:.*}", tabby)
    llama_app.router.add_route("*", "/{path:.*}", llama)
    async with TestServer(tabby_app) as stock, TestServer(llama_app) as qwen, ClientSession() as session:
        monkeypatch.setattr(gpu_router, "_TABBY", str(stock.make_url("/")).rstrip("/"))
        monkeypatch.setattr(gpu_router, "_LLAMA", str(qwen.make_url("/")).rstrip("/"))
        router = gpu_router.Router(session)
        async with TestClient(TestServer(router.application())) as client:
            async with client.post(_CHAT, json={"model": "qwen4", "top_k": 20, "stream": True}) as response:
                assert await response.content.readline() == b"data: first\n"
                assert router.lock.locked()
                switch = asyncio.ensure_future(client.post(_CHAT, json={"model": "stock"}))
                assert await (await client.get("/metrics")).text() == "ok"
                assert events == ["/v1/status", "/v1/model/unload", "/metrics"]
                release.set()
                assert b"data: [DONE]" in await response.read()
            assert await (await switch).text() == "ok"
            assert events[-3:] == ["done", "terminate", _CHAT]
            spawn.assert_awaited_once()
            process.wait.assert_awaited_once()


@pytest.mark.parametrize("busy", [True, False])
async def test_failed_switch_never_uses_stock(monkeypatch: pytest.MonkeyPatch, *, busy: bool) -> None:
    async def status(request: web.Request) -> web.Response:
        return web.json_response({"jobs": ["active"] if busy else [], "model": None})

    tabby_app = web.Application()
    tabby_app.router.add_get("/v1/status", status)
    spawn = AsyncMock(return_value=Mock(returncode=1))
    monkeypatch.setattr(asyncio, "create_subprocess_exec", spawn)
    async with TestServer(tabby_app) as stock, ClientSession() as session:
        monkeypatch.setattr(gpu_router, "_TABBY", str(stock.make_url("/")).rstrip("/"))
        router = gpu_router.Router(session)
        async with TestClient(TestServer(router.application())) as client:
            async with client.post(_CHAT, json={"model": "qwen4"}) as response:
                assert response.status == 503
            assert spawn.await_count == int(not busy)
            assert router.llama is None
            assert not router.lock.locked()


if __name__ == "__main__":
    pytest_bazel.main()
