"""Smoke test: `build_mcp` parses the fixed Grocy spec without raising."""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

import httpx2
import pytest
import pytest_bazel
from fastmcp import Client, FastMCP
from fastmcp.exceptions import ToolError
from prometheus_client import REGISTRY

from grocy_mcp.batch_tools import build_batch_tools_mcp
from grocy_mcp.client import GrocyClient
from grocy_mcp.mcp_types import ServerSettings
from grocy_mcp.request_scoped_openapi import borrowed_http_client_provider
from grocy_mcp.server import build_mcp, record_tool_count


@pytest.fixture
async def plain_mcp() -> AsyncIterator[FastMCP]:
    settings = ServerSettings(grocy_url="https://grocy.example.com")
    async with GrocyClient(base_url=f"{settings.grocy_url}/api") as client:
        yield build_mcp(settings, client_provider=borrowed_http_client_provider(client))


async def test_record_tool_count_exports_metric(plain_mcp: FastMCP) -> None:
    tool_count = await record_tool_count(plain_mcp)

    assert tool_count > 0
    assert REGISTRY.get_sample_value("grocy_mcp_tools") == tool_count


@pytest.fixture
async def single_item_client() -> AsyncIterator[tuple[Client, list[str]]]:
    """Record any request that gets past input validation."""
    requests: list[str] = []

    def backend(request: httpx2.Request) -> httpx2.Response:
        requests.append(request.url.path)
        return httpx2.Response(200, json={"created_object_id": 42})

    settings = ServerSettings(grocy_url="https://grocy.example.com", max_batch_size=1)
    async with GrocyClient(base_url=f"{settings.grocy_url}/api", transport=httpx2.MockTransport(backend)) as client:
        mcp = build_mcp(settings, client_provider=borrowed_http_client_provider(client))
        async with Client(mcp) as caller:
            yield caller, requests


async def test_configured_batch_limit_is_advertised_and_rejects_writes_before_dispatch(
    single_item_client: tuple[Client, list[str]],
) -> None:
    caller, requests = single_item_client
    schemas = {tool.name: tool.input_schema.get("properties", {}) for tool in await caller.list_tools()}
    assert schemas["entities_create"]["items"]["maxItems"] == 1
    assert schemas["entities_list"]["entity_types"]["maxItems"] == 1
    for field in ("entry_ids", "products"):
        variants = schemas["stock_entries_list"][field]["anyOf"]
        assert next(v for v in variants if v["type"] == "array")["maxItems"] == 1
    item = {"entity_type": "product_groups", "body": {"name": "fruit"}}
    for name, args in (
        ("entities_create", {"items": [item, item]}),
        ("entities_list", {"entity_types": ["products", "locations"]}),
        ("stock_entries_list", {"entry_ids": [1, 2]}),
        ("stock_entries_list", {"products": ["fruit", "bread"]}),
    ):
        result = await caller.call_tool_mcp(name, args)
        assert result.is_error, name
    assert requests == []

    accepted = await caller.call_tool_mcp("entities_create", {"items": [item]})
    assert not accepted.is_error
    assert requests == ["/api/objects/product_groups"]


async def test_generic_entity_restrictions_apply_before_dispatch(single_item_client: tuple[Client, list[str]]) -> None:
    caller, requests = single_item_client
    for entity in ("stock", "shopping_list"):
        result = await caller.call_tool_mcp(
            "entities_create", {"items": [{"entity_type": entity, "body": {"amount": 1}}]}
        )
        assert result.is_error, entity

    result = await caller.call_tool_mcp("entities_list", {"entity_types": ["shopping_list"]})
    assert result.is_error
    assert requests == []


async def test_batch_client_dependency_failure_is_mcp_error_before_body() -> None:
    dependency_entries = 0

    class RejectedClient:
        async def __aenter__(self) -> GrocyClient:
            nonlocal dependency_entries
            dependency_entries += 1
            raise ToolError("Backend authentication failed")

        async def __aexit__(self, *_: object) -> None:
            pass

    def rejected_client() -> RejectedClient:
        return RejectedClient()

    settings = ServerSettings(grocy_url="https://grocy.example.com")
    mcp = build_mcp(settings, client_provider=rejected_client)
    async with Client(mcp) as mcp_client:
        with pytest.raises(ToolError, match="Backend authentication failed"):
            await mcp_client.call_tool("entities_list", {"entity_types": ["products"]})

    assert dependency_entries == 1


async def test_batch_client_dependency_is_hidden_and_lives_for_one_call() -> None:
    entered: list[GrocyClient] = []
    exited: list[GrocyClient] = []
    backend_requests: list[str] = []

    async def backend(request: httpx2.Request) -> httpx2.Response:
        backend_requests.append(request.url.path)
        return httpx2.Response(200, json=[])

    @asynccontextmanager
    async def per_call_client() -> AsyncIterator[GrocyClient]:
        async with GrocyClient(
            base_url="https://grocy.example.com/api", transport=httpx2.MockTransport(backend)
        ) as client:
            entered.append(client)
            try:
                yield client
            finally:
                exited.append(client)

    settings = ServerSettings(grocy_url="https://grocy.example.com")
    injected = build_batch_tools_mcp(settings, client_provider=per_call_client)
    injected_schemas = {tool.name: tool.parameters for tool in await injected.list_tools()}
    async with Client(injected) as mcp_client:
        result = await mcp_client.call_tool_mcp("entities_list", {"entity_types": ["products", "locations"]})

    assert all("client" not in schema.get("properties", {}) for schema in injected_schemas.values())
    assert result.is_error is False
    assert sorted(backend_requests) == ["/api/objects/locations", "/api/objects/products"]
    assert len(entered) == 1
    assert exited == entered
    assert entered[0].is_closed


if __name__ == "__main__":
    pytest_bazel.main()
