"""Dev tool: dump all MCP tool definitions to stdout as JSON.

Usage:
    bb run //grocy_mcp:dump_tools_bin
"""

from __future__ import annotations

import asyncio
import json
from typing import Never

from fastmcp import FastMCP

from grocy_mcp.mcp_types import ServerSettings
from grocy_mcp.server import build_mcp


def schema_server() -> FastMCP:
    """Build the real tool catalog without a household connection."""

    def offline() -> Never:
        raise RuntimeError("Grocy schema inspection cannot make backend requests")

    return build_mcp(ServerSettings(grocy_url="https://grocy.example.com"), client_provider=offline)


async def _main() -> None:
    tools = await schema_server().list_tools()
    all_tools = [tool.to_mcp_tool().model_dump(mode="json") for tool in tools]
    print(json.dumps(all_tools, indent=2))


if __name__ == "__main__":
    asyncio.run(_main())
