from __future__ import annotations

import httpx2
import pytest_bazel
from mcp.client.session import ClientSession
from mcp.client.streamable_http import streamable_http_client

from x.google_mcp_server.server import create_app


async def test_create_app_has_public_health_and_protected_gmail_and_calendar_mcp() -> None:
    app = create_app(google_access_token="test-google-access-token", bearer="test-bearer")
    async with (
        app.router.lifespan_context(app),
        httpx2.AsyncClient(transport=httpx2.ASGITransport(app=app), base_url="http://test") as client,
    ):
        assert (await client.get("/healthz")).status_code == 200

        for path, tool in (("/gmail/mcp", "labels_get"), ("/calendar/mcp", "list_events")):
            assert (await client.post(path, json={"jsonrpc": "2.0"})).status_code == 401
            async with (
                httpx2.AsyncClient(
                    transport=httpx2.ASGITransport(app=app), headers={"Authorization": "Bearer test-bearer"}
                ) as authorized,
                streamable_http_client(str(client.base_url.join(path)), http_client=authorized) as (read, write),
                ClientSession(read, write) as session,
            ):
                await session.initialize()
                assert tool in {entry.name for entry in (await session.list_tools()).tools}


if __name__ == "__main__":
    pytest_bazel.main()
