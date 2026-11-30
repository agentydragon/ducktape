"""Handwritten Grocy batch tools share one authenticated client per MCP call."""

from __future__ import annotations

from fastmcp import FastMCP

from grocy_mcp.batch_context import BatchContext
from grocy_mcp.client import GrocyClient
from grocy_mcp.entity_tools import register_entity_tools
from grocy_mcp.expiry_tools import register_expiry_tools
from grocy_mcp.mcp_types import ServerSettings
from grocy_mcp.product_tools import register_product_tools
from grocy_mcp.reference_tools import register_reference_tools
from grocy_mcp.request_scoped_openapi import HTTPClientProvider
from grocy_mcp.shopping_tools import register_shopping_tools
from grocy_mcp.stock_entry_tools import register_stock_entry_tools
from grocy_mcp.stock_tools import register_stock_tools


def build_batch_tools_mcp(settings: ServerSettings, *, client_provider: HTTPClientProvider[GrocyClient]) -> FastMCP:
    """A bare FastMCP with only the custom batch tools — no OpenAPI-generated tools, no auth.

    Registration reads only the tool signatures, so the provider is not called
    until a tool invocation.
    """
    mcp: FastMCP = FastMCP(name="grocy-batch-tools")
    register_batch_tools(mcp, settings, client_provider=client_provider)
    return mcp


def register_batch_tools(
    mcp: FastMCP, settings: ServerSettings, *, client_provider: HTTPClientProvider[GrocyClient]
) -> None:
    """Register custom batch tools on an existing FastMCP instance."""
    ctx = BatchContext(settings=settings, client_provider=client_provider)
    register_entity_tools(mcp, ctx)
    register_stock_tools(mcp, ctx)
    register_stock_entry_tools(mcp, ctx)
    register_reference_tools(mcp, ctx)
    register_product_tools(mcp, ctx)
    register_shopping_tools(mcp, ctx)
    register_expiry_tools(mcp, ctx)
