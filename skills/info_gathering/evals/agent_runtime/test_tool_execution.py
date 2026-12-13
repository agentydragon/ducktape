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
from skills.info_gathering.evals.agent_runtime.agent import Agent, _make_strict_function_tool, _tool_result_to_openai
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


@pytest.mark.parametrize("with_text_copy", [False, True])
def test_structured_tool_output_retains_data_after_null_removal(with_text_copy: bool) -> None:
    data = {"values": ["a\x00b", {"name": "c\x00d"}]}
    result = ToolResult.structured(data)
    if with_text_copy:
        result.content.append(TextContent(text=json.dumps(data)))
    output = _tool_result_to_openai(result)
    warning, body = output.split("\n", 1)
    assert re.search(r"\b2\b", warning)
    assert json.loads(body) == {"values": ["ab", {"name": "cd"}]}


def test_tool_error_preserves_text_blocks_after_null_removal() -> None:
    result = ToolResult(content=[TextContent(text="a\x00"), TextContent(text="b\x00\x00")], is_error=True)
    prefix, warning, *body = _tool_result_to_openai(result).splitlines()
    assert prefix == "ERROR"
    assert re.search(r"\b3\b", warning)
    assert body == ["a", "b"]


def test_tool_output_prefers_distinct_text_and_preserves_empty_lists() -> None:
    data = {"key": 42}
    assert _tool_result_to_openai(ToolResult(content=[TextContent(text="answer")], structured_content=data)) == "answer"
    assert _tool_result_to_openai(ToolResult.structured([])) == "[]"


def test_image_output_fails_explicitly() -> None:
    result = ToolResult(content=[ImageContent(mime_type="image/png", data="data"), TextContent(text="a\x00")])
    with pytest.raises(NotImplementedError, match="image/png"):
        _tool_result_to_openai(result)


if __name__ == "__main__":
    pytest_bazel.main()
