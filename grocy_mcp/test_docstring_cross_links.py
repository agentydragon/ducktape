"""Static check: every `tool_name` mentioned in a tool docstring resolves to a real tool.

Catches typos and stale references after a rename. Runs against an
in-process MCP server built from the cached OpenAPI spec — no Grocy
container needed.
"""

from __future__ import annotations

import re

import pytest_bazel
from fastmcp import Client

from grocy_mcp.dump_tools import schema_server

# Tokens that appear backtick-quoted in tool descriptions but that no tool's
# schema carries as a property name or enum value — function parameter names,
# response dict keys, and OpenAPI tokens.
_RESIDUAL_TOKENS: set[str] = {
    # Function parameters and response dict keys not in Pydantic models
    "days_ahead",
    "days_overdue",
    "days_until_expiry",
    "deficit",
    "done",
    "entry_ids",
    "factor",
    "from_location",
    "from_qu_id",
    "min_amount",
    "to_location",
    "to_qu_id",
    # OpenAPI-generated tokens not in our models
    "force_serve_as",
    "picture",
    # Literal string/boolean values used as parameter values in descriptions
    "brief",
    "full",
    "true",
}


def _schema_tokens(node: object) -> set[str]:
    """Property names and string enum values anywhere in a JSON schema, `$defs` included."""
    match node:
        case dict():
            own = set(node.get("properties", {})) | {value for value in node.get("enum", []) if isinstance(value, str)}
            return own.union(*(_schema_tokens(child) for child in node.values()))
        case list():
            return set().union(*(_schema_tokens(child) for child in node))
        case _:
            return set()


async def test_docstring_cross_links_resolve() -> None:
    """Every backtick-quoted identifier in a tool description resolves to a live tool."""
    async with Client(schema_server()) as client:
        tools = await client.list_tools()

    actual_names = {t.name for t in tools}
    tool_ref_re = re.compile(r"`([a-z][a-z0-9_]*)`")
    known_non_tools = _RESIDUAL_TOKENS | _schema_tokens([[tool.input_schema, tool.output_schema] for tool in tools])

    def _refs_in(text: str) -> set[str]:
        return {tok for tok in tool_ref_re.findall(text) if tok not in known_non_tools}

    missing: dict[str, set[str]] = {}
    for tool in tools:
        candidates = _refs_in(tool.description or "")
        schema = tool.input_schema or {}
        for prop in (schema.get("properties") or {}).values():
            candidates |= _refs_in(prop.get("description", "") or "")
        unresolved = candidates - actual_names
        if unresolved:
            missing[tool.name] = unresolved

    assert not missing, f"Tool docs reference unknown tool names: {missing}"


if __name__ == "__main__":
    pytest_bazel.main()
