"""Tests for tool execution: errors, malformed input, sanitization, and schema generation."""

from __future__ import annotations

import json
import re
from typing import Any, Literal

import pytest
import pytest_bazel
from fastmcp import FastMCP
from fastmcp.client import Client
from fastmcp.exceptions import ToolError

from openai_utils.model import FunctionCallItem, FunctionCallOutputItem, ResponseOutItem, UserMessage
from openai_utils.pydantic_strict_mode import OpenAIStrictModeBaseModel
from openai_utils.testing.responses import DecoratorMock, PlayGen, raw_tool_roundtrip
from skills.info_gathering.evals.agent_runtime.agent import Agent, _make_strict_function_tool, _sanitize_tool_result
from skills.info_gathering.evals.agent_runtime.mcp_provider import MCPToolProvider
from skills.info_gathering.evals.agent_runtime.testing.handlers import TextCaptureHandler, run_until_text
from skills.info_gathering.evals.agent_runtime.testing.mcp.echo_server import ECHO_TOOL_NAME
from skills.info_gathering.evals.agent_runtime.tool_provider import ImageContent, TextContent, ToolResult


def test_agent_tool_boundary_validates_nested_union() -> None:
    object_variant: dict[str, Any] = {"type": "object", "properties": {}}
    schema = {
        "type": "object",
        "properties": {"payload": {"anyOf": [{"type": "string"}, object_variant]}},
        "required": ["payload"],
        "additionalProperties": False,
    }
    with pytest.raises(ValueError, match="additionalProperties"):
        _make_strict_function_tool("sample", "sample", schema)
    object_variant["additionalProperties"] = False
    assert _make_strict_function_tool("sample", "sample", schema).strict is True


class SendMessageInput(OpenAIStrictModeBaseModel):
    mime: Literal["text/markdown", "text/plain"]
    content: str


class ValidationServer(FastMCP):
    """FastMCP server with a tool that validates input strictly."""

    def __init__(self):
        super().__init__("validator")

        def send_message(mime: Literal["text/markdown", "text/plain"], content: str) -> dict[str, Any]:
            """Send a message with mime type validation."""
            if mime == "text/plain":
                raise ToolError("Validation error: Only text/markdown is supported, not text/plain")
            return {"ok": True, "message": content}

        self.tool(output_schema=None)(send_message)


@pytest.fixture
def validation_server() -> ValidationServer:
    """ValidationServer with typed tool access."""
    return ValidationServer()


async def test_tool_error_continues_turn(validation_server) -> None:
    @DecoratorMock.mock()
    def mock(m: DecoratorMock):
        yield
        error = yield from raw_tool_roundtrip(
            m.tool_call("send_message", SendMessageInput(mime="text/plain", content="Hello"))
        )
        assert error.startswith("ERROR\n")
        assert "text/markdown" in error
        reply = yield from raw_tool_roundtrip(
            m.tool_call("send_message", SendMessageInput(mime="text/markdown", content="Hello"))
        )
        assert json.loads(reply) == {"ok": True, "message": "Hello"}
        yield m.assistant_text("Successfully sent message")

    async with Client(validation_server) as client:
        capture = TextCaptureHandler()
        agent = Agent(tool_provider=MCPToolProvider(client), client=mock, handlers=[capture], tool_choice="required")
        agent.process_message(UserMessage.text("send message"))
        assert await run_until_text(agent, capture) == "Successfully sent message"


@pytest.mark.parametrize(
    ("arguments", "error"),
    [('{"text": "unterminated string', "Invalid JSON"), ('["not", "an", "object"]', "must be a JSON object")],
)
async def test_bad_arguments_do_not_block_other_calls(mcp_tool_provider_echo, arguments: str, error: str) -> None:
    @DecoratorMock.mock()
    def client(m: DecoratorMock) -> PlayGen:
        yield None
        retry = yield [
            FunctionCallItem(name=ECHO_TOOL_NAME, arguments=arguments, call_id="bad"),
            m.tool_call(ECHO_TOOL_NAME, {"text": "good call"}, call_id="good"),
        ]
        outputs = [item for item in retry.input if isinstance(item, FunctionCallOutputItem)]
        assert [item.call_id for item in outputs] == ["bad", "good"]
        assert outputs[0].output.startswith("ERROR\n")
        assert error in outputs[0].output
        assert json.loads(outputs[1].output) == {"echo": "good call"}
        yield m.assistant_text("done")

    capture = TextCaptureHandler()
    agent = Agent(tool_provider=mcp_tool_provider_echo, client=client, handlers=[capture], tool_choice="required")
    agent.process_message(UserMessage.text("use echo"))
    assert await run_until_text(agent, capture) == "done"


@pytest.mark.parametrize("output_first", [False, True])
async def test_supplied_output_prevents_execution_and_survives_replay(
    mcp_tool_provider_echo, output_first: bool
) -> None:
    @DecoratorMock.mock()
    def client(m: DecoratorMock) -> PlayGen:
        yield None
        call = m.tool_call(ECHO_TOOL_NAME, {"text": "do not run"}, call_id="supplied")
        output = FunctionCallOutputItem(call_id=call.call_id, output='{"echo": "already answered"}')
        first: list[ResponseOutItem] = [output, call] if output_first else [call, output]
        followup = yield first
        assert followup.input == first
        replay = yield call
        assert replay.input == [*first, call]
        yield m.assistant_text("done")

    capture = TextCaptureHandler()
    agent = Agent(tool_provider=mcp_tool_provider_echo, client=client, handlers=[capture], tool_choice="auto")
    assert await run_until_text(agent, capture) == "done"


def test_no_nulls_unchanged():
    result = ToolResult(content=[TextContent(text="clean")], is_error=False)
    sanitized = _sanitize_tool_result(result)
    assert sanitized.content == result.content


def _assert_null_notice(text: str, *, count: int) -> None:
    """The notice is prose for the model; the removed-null count is the part that has to be right."""
    assert re.search(rf"\b{count}\b", text)


def test_nulls_in_text():
    result = ToolResult(content=[TextContent(text="a\x00b\x00c")], is_error=False)
    sanitized = _sanitize_tool_result(result)
    first_item = sanitized.content[0]
    assert isinstance(first_item, TextContent)
    text = first_item.text
    assert text.endswith("abc")
    assert text != "abc"
    _assert_null_notice(text, count=2)


def test_nulls_in_structured():
    result = ToolResult(
        content=[TextContent(text="kept")], structured_content={"k": "v\x00", "nested": {"d": "x\x00"}}, is_error=False
    )
    sanitized = _sanitize_tool_result(result)
    assert sanitized.structured_content == {"k": "v", "nested": {"d": "x"}}
    first_item = sanitized.content[0]
    assert isinstance(first_item, TextContent)
    assert first_item.text.endswith("kept")
    assert first_item.text != "kept"
    _assert_null_notice(first_item.text, count=2)


def test_empty_content_nulls_in_structured():
    result = ToolResult(content=[], structured_content={"a": "b\x00"}, is_error=False)
    sanitized = _sanitize_tool_result(result)
    assert len(sanitized.content) == 1
    first_item = sanitized.content[0]
    assert isinstance(first_item, TextContent)
    _assert_null_notice(first_item.text, count=1)


def test_prepends_to_first_text_block():
    result = ToolResult(content=[TextContent(text="a\x00"), TextContent(text="b\x00")], is_error=False)
    sanitized = _sanitize_tool_result(result)
    first_item = sanitized.content[0]
    second_item = sanitized.content[1]
    assert isinstance(first_item, TextContent)
    assert isinstance(second_item, TextContent)
    assert first_item.text.endswith("a")
    assert first_item.text != "a"
    _assert_null_notice(first_item.text, count=2)
    assert second_item.text == "b"


def test_inserts_before_non_text_first_block():
    result = ToolResult(
        content=[ImageContent(mime_type="image/png", data="data"), TextContent(text="a\x00")], is_error=False
    )
    sanitized = _sanitize_tool_result(result)
    assert len(sanitized.content) == 3
    first_item = sanitized.content[0]
    assert isinstance(first_item, TextContent)
    _assert_null_notice(first_item.text, count=1)
    assert isinstance(sanitized.content[1], ImageContent)


def test_nested_structures():
    result = ToolResult(
        content=[TextContent(text="x")], structured_content={"a": {"b": {"c": ["x\x00", "y\x00"]}}}, is_error=False
    )
    sanitized = _sanitize_tool_result(result)
    assert sanitized.structured_content == {"a": {"b": {"c": ["x", "y"]}}}


def test_preserves_error_flag():
    result = ToolResult(content=[TextContent(text="err\x00")], is_error=True)
    sanitized = _sanitize_tool_result(result)
    assert sanitized.is_error is True


if __name__ == "__main__":
    pytest_bazel.main()
