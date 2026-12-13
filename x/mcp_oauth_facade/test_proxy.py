from __future__ import annotations

import pytest
import pytest_bazel
from fastmcp import FastMCP
from fastmcp.client import Client
from fastmcp.exceptions import ToolError
from pydantic import AnyHttpUrl

from mcp_infra.testing.remote_server import as_remote_server
from x.mcp_oauth_facade.config import FacadeSettings, HttpUpstream, StaticBearerClientAuth
from x.mcp_oauth_facade.server import build_server
from x.mcp_oauth_facade.tool_filter import ToolFilter


@pytest.mark.parametrize("policy", [None, ToolFilter(allow={"search_nodes", "read_node"})], ids=["open", "read-only"])
async def test_facade_tool_access(policy: ToolFilter | None) -> None:
    downstream = FastMCP("downstream")
    trashed: list[str] = []

    @downstream.tool
    async def search_nodes(text: str) -> str:
        return f"found: {text}"

    @downstream.tool
    async def read_node() -> str:
        return "read"

    @downstream.tool
    async def trash_node(node: str) -> str:
        trashed.append(node)
        return "trashed"

    async with as_remote_server(downstream) as remote:
        settings = FacadeSettings(
            client_auth=StaticBearerClientAuth(static_bearer="client-token"),
            upstream=HttpUpstream(url=AnyHttpUrl(remote.url), bearer_token="server-pat"),
            facade_name="Test Facade",
            tools=policy,
        )
        facade, _ = build_server(settings)
        async with Client(facade) as client:
            names = {tool.name for tool in await client.list_tools()}
            result = await client.call_tool_mcp("search_nodes", {"text": "hi"})
            assert result.is_error is False
            assert result.content[0].text == "found: hi"
            if policy is None:
                assert names == {"search_nodes", "read_node", "trash_node"}
                await client.call_tool("trash_node", {"node": "example"})
                assert trashed == ["example"]
            else:
                assert names == {"search_nodes", "read_node"}
                with pytest.raises(ToolError):
                    await client.call_tool("trash_node", {"node": "example"})
                assert not trashed


if __name__ == "__main__":
    pytest_bazel.main()
