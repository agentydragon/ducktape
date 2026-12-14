"""Pytest fixtures for agent runtime tests."""

from collections.abc import AsyncIterator

import pytest
from fastmcp.client import Client

from openai_utils.testing.fixtures import live_openai_model, mock_or_live
from skills.info_gathering.evals.agent_runtime.mcp_provider import MCPToolProvider
from skills.info_gathering.evals.agent_runtime.testing.mcp.echo_server import make_echo_server


@pytest.fixture
async def mcp_tool_provider_echo() -> AsyncIterator[MCPToolProvider]:
    async with Client(make_echo_server()) as client:
        yield MCPToolProvider(client)
