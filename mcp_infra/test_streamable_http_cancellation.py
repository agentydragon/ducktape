"""Regression test for #5786: a mid-flight client cancellation must not wedge `/mcp`.

mcp-sdk v1's `StreamableHTTPSessionManager` shared one task group across requests; its
`except Exception` missed `CancelledError`, so the first cancelled request tore the group down
and every later request failed until restart (upstream `modelcontextprotocol/python-sdk#820`,
`#1219`).

Scope: `Client(url)` defaults to `mode="auto"`, which negotiates the modern 2026-07-28 era
against fastmcp v4. That era's per-request task group cannot exhibit the bug, so a pass proves
only that the modern protocol survives cancellation. The legacy path (`mode="legacy"`) still
runs the v1 shared-task-group code and stays exposed. A clean loopback cancellation did not
reliably reproduce the legacy wedge in ad hoc testing, so no negative assertion is attempted:
it would be flaky, not evidence.
"""

from __future__ import annotations

import asyncio
import contextlib
import threading

import anyio
import pytest_bazel
from fastmcp import Client, FastMCP

from mcp_infra.testing.remote_server import as_remote_server


async def test_follow_up_request_succeeds_after_mid_flight_cancellation() -> None:
    server = FastMCP("wedge_repro")
    # The server runs on its own thread and event loop (`as_remote_server`), hence a
    # `threading.Event` to know the request reached the tool before cancelling it.
    slow_call_started = threading.Event()

    @server.tool()
    async def slow() -> str:
        slow_call_started.set()
        await anyio.sleep(3600)  # Always cancelled long before this elapses.
        return "done"

    @server.tool()
    async def ping() -> str:
        return "pong"

    async with as_remote_server(server) as spec, Client(spec.url) as client:
        call = asyncio.ensure_future(client.call_tool("slow", {}))
        if not await asyncio.to_thread(slow_call_started.wait, 10):
            raise TimeoutError("slow tool never started executing on the server")
        call.cancel()
        with contextlib.suppress(BaseException):
            await call

        async with Client(spec.url) as retry_client:
            result = await retry_client.call_tool("ping", {})

    assert not result.is_error
    assert result.data == "pong"


if __name__ == "__main__":
    pytest_bazel.main()
