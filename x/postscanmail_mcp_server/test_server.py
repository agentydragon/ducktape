"""Smoke + behavior tests for the PostScan Mail FastMCP server.

Uses respx to mock the upstream REST API and FastMCP's in-process Client
to exercise the registered tools end-to-end without spinning up uvicorn.
"""

from __future__ import annotations

from collections.abc import AsyncIterator

import pytest
import pytest_bazel
import respx
from fastmcp import Client

from x.postscanmail_mcp_server.server import BASE_URL, build_client, build_mcp

TEST_API_KEY = "test-key"
ACTIONS = ("open", "discard", "rescan", "shred")


@pytest.fixture
async def mcp_client() -> AsyncIterator[Client]:
    async with build_client(TEST_API_KEY) as http, Client(build_mcp(http)) as client:
        yield client


@pytest.fixture
async def respx_router() -> AsyncIterator[respx.Router]:
    async with respx.mock(base_url=BASE_URL, assert_all_called=True) as router:
        yield router


async def test_advertised_tools_and_approval_hints(mcp_client: Client) -> None:
    reads = {"list_items", "list_automation_rules"}
    reversible = {"set_automation_rule", *(f"cancel_{action}" for action in ACTIONS)}
    requests = {f"request_{action}" for action in ACTIONS}
    tools = await mcp_client.list_tools()
    assert {tool.name for tool in tools} == reads | reversible | requests
    for tool in tools:
        hints = tool.annotations
        assert hints is not None, tool.name
        assert bool(hints.read_only_hint) == (tool.name in reads), tool.name
        if tool.name not in reads:
            # Paid scans are irreversible but additive. Only discard and shred remove mail.
            assert hints.destructive_hint is (tool.name in {"request_discard", "request_shred"}), tool.name
            assert bool(hints.idempotent_hint) == (tool.name in reversible), tool.name


def _page_body(items: list[dict]) -> dict:
    """A realistic Laravel `LengthAwarePaginator` envelope."""
    return {
        "status": 1,
        "data": {
            "current_page": 1,
            "last_page": 1,
            "per_page": 10,
            "total": len(items),
            "next_page_url": None,
            "prev_page_url": None,
            "data": items,
        },
    }


async def test_list_items_forwards_query_params_and_api_key(mcp_client: Client, respx_router: respx.Router) -> None:
    route = respx_router.get("/items").respond(json=_page_body([]))
    result = await mcp_client.call_tool("list_items", {"sort_order": "asc", "page": 3})
    # query params + api key are forwarded unchanged
    assert dict(route.calls.last.request.url.params) == {"sort_order": "asc", "page": "3"}
    assert route.calls.last.request.headers["x-api-key"] == TEST_API_KEY
    assert result.structured_content is not None
    page = result.structured_content
    assert page["items"] == []
    assert page["total"] == 0


async def test_list_items_parses_typed_page(mcp_client: Client, respx_router: respx.Router) -> None:
    item = {
        "mail_id": "217547",
        "sender_name": "Charles Schwab",
        "address_id": 1730,
        "ai_summary": ["Sender Name: Schwab", "Overall Subject: Fee notice"],
        "ai_summary_version": "v1",
        "cover_image": "https://psm.example/cover.png?signature=x",
        "pdf_content": "https://psm.example/mail.pdf?signature=y",
        "pdf_metadata": {
            "received_at": "2026-06-20 01:05:18",
            "current_status": "Inbox",
            "uploaded_from_address": {"city": "San Francisco", "state": "CA", "postal_code": "94108"},
        },
    }
    respx_router.get("/items").respond(json=_page_body([item, item]))
    result = await mcp_client.call_tool("list_items", {})
    assert result.structured_content is not None
    page = result.structured_content
    assert page["total"] == 2
    assert len(page["items"]) == 2
    got = page["items"][0]
    assert got["mail_id"] == "217547"
    assert got["sender_name"] == "Charles Schwab"
    assert got["ai_summary"] == ["Sender Name: Schwab", "Overall Subject: Fee notice"]
    assert got["pdf_content"].startswith("https://psm.example/mail.pdf")
    assert got["pdf_metadata"]["received_at"] == "2026-06-20 01:05:18"
    assert got["pdf_metadata"]["uploaded_from_address"]["city"] == "San Francisco"


async def test_list_automation_rules_parses(mcp_client: Client, respx_router: respx.Router) -> None:
    body = _page_body(
        [
            {
                "user_full_name": "M Pokorny",
                "auto_scan": True,
                "auto_shred": False,
                "auto_discard": False,
                "auto_ai_summary": True,
                "last_changed_at": "2026-05-29 18:33:09",
            }
        ]
    )
    respx_router.get("/user-defined-rules/system-user-defined-rules").respond(json=body)
    result = await mcp_client.call_tool("list_automation_rules", {})
    assert result.structured_content is not None
    page = result.structured_content
    assert page["total"] == 1
    assert page["rules"][0]["auto_scan"] is True
    assert page["rules"][0]["auto_shred"] is False
    assert page["rules"][0]["auto_ai_summary"] is True


async def test_set_automation_rule_encodes_bool_as_int(mcp_client: Client, respx_router: respx.Router) -> None:
    route = respx_router.put("/user-defined-rules/update-system-user-defined-rule").respond(json={"ok": True})
    await mcp_client.call_tool("set_automation_rule", {"automation_name": "auto_scan", "is_active": False})
    assert route.calls.last.request.read() == b'{"automation_name":"auto_scan","is_active":0}'


@pytest.mark.parametrize("action", ACTIONS)
@pytest.mark.parametrize(("verb", "suffix"), [("request", ""), ("cancel", "/cancel")])
async def test_address_actions_dispatch_to_right_url(
    action: str, verb: str, suffix: str, mcp_client: Client, respx_router: respx.Router
) -> None:
    route = respx_router.post(f"/addresses/addr-1/items/actions/{action}{suffix}").respond(json={"queued": 2})
    await mcp_client.call_tool(f"{verb}_{action}", {"address_id": "addr-1", "mail_ids": ["m1", "m2"]})
    assert route.calls.last.request.read() == b'{"mail_ids":["m1","m2"]}'


if __name__ == "__main__":
    pytest_bazel.main()
