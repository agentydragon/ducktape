"""A minimal MCP server answered entirely through `mcp_message` control requests, for driving
Claude Code's SDK MCP host role (`sdkMcpServers`) from the harness tests, not a real subprocess.

The tool registry and its execution run on a real `fastmcp.FastMCP` server reached over an
in-memory `fastmcp` `Client` (the same in-process pattern as
`x/postscanmail_mcp_server/conftest.py`); only the outer JSON-RPC-over-`mcp_message` envelope, which
is Claude's own control-protocol framing and not part of MCP itself, is handled directly.
"""

from __future__ import annotations

from typing import Any

from fastmcp import Client, FastMCP
from fastmcp.client.transports import FastMCPTransport
from mcp.types import TextContent

from agentplane.native.claude import driver, wire


class DriverMcpServer:
    """Answers one driver-hosted server's `initialize` / `notifications/initialized` / `tools/list`
    / `tools/call` JSON-RPC round trip, each arriving as a correlated `mcp_message`."""

    def __init__(self, name: str, server: FastMCP):
        self.name = name
        self._client = Client(FastMCPTransport(server))

    async def respond(self, frame: dict[str, Any]) -> wire.ControlResponse | None:
        match wire.parse_frame(frame):
            case wire.ControlRequestFrame(
                request_id=request_id, request=wire.McpMessage(server_name=name, message=message)
            ) if name == self.name:
                # Even notifications need a reply envelope to complete the SDK handshake.
                reply = {"jsonrpc": "2.0", "id": message.get("id"), "result": await self._result(message)}
                return driver.mcp_response(request_id, reply)
        return None

    async def _result(self, message: dict[str, Any]) -> dict[str, Any]:
        match message.get("method"):
            case "initialize":
                return {
                    "protocolVersion": "2025-11-25",
                    "capabilities": {"tools": {}},
                    "serverInfo": {"name": self.name, "version": "0.1"},
                }
            case "tools/list":
                async with self._client:
                    tools = await self._client.list_tools()
                return {
                    "tools": [
                        {"name": tool.name, "description": tool.description, "inputSchema": tool.input_schema}
                        for tool in tools
                    ]
                }
            case "tools/call":
                params = message.get("params") or {}
                async with self._client:
                    result = await self._client.call_tool(
                        params.get("name", ""), params.get("arguments") or {}, raise_on_error=False
                    )
                content = [
                    {"type": "text", "text": block.text} for block in result.content if isinstance(block, TextContent)
                ]
                return {"content": content, "isError": result.is_error}
            case _:
                return {}
