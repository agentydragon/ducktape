"""Tests for message processing, forwarding, and reasoning threading."""

from __future__ import annotations

import json

import pytest_bazel

from openai_utils.model import (
    AssistantMessage,
    FunctionCallItem,
    FunctionCallOutputItem,
    InputItem,
    ReasoningItem,
    SystemMessage,
    UserMessage,
)
from openai_utils.testing.responses import DecoratorMock, PlayGen
from skills.info_gathering.evals.agent_runtime.agent import Agent
from skills.info_gathering.evals.agent_runtime.testing.handlers import TextCaptureHandler, run_until_text
from skills.info_gathering.evals.agent_runtime.testing.mcp.echo_server import ECHO_TOOL_NAME, EchoInput
from skills.info_gathering.evals.agent_runtime.testing.mcp.responses import EchoMock


async def test_mixed_reasoning_fc_ordering(mcp_tool_provider_echo) -> None:
    """Local tool results follow all output items, including text after a call."""

    @EchoMock
    def mock(m: EchoMock):
        yield None
        yield [m.make_item_reasoning(), m.echo_call("hi"), m.assistant_text("done")]

    agent = Agent(tool_provider=mcp_tool_provider_echo, client=mock, handlers=[], tool_choice="auto")
    agent.process_message(UserMessage.text("start"))
    await agent.step()

    messages = agent.to_openai_messages()
    assert [type(item) for item in messages] == [
        UserMessage,
        ReasoningItem,
        FunctionCallItem,
        AssistantMessage,
        FunctionCallOutputItem,
    ]


async def test_reasoning_and_call_ids_survive_multiple_turns(mcp_tool_provider_echo) -> None:
    """Test that reasoning items are properly threaded with their function calls across turns."""

    @DecoratorMock
    def mock(m: DecoratorMock) -> PlayGen:
        request = yield None
        assert request.tool_choice == "auto"
        expected: list[InputItem] = [SystemMessage.text("Use echo."), UserMessage.text("say hi")]
        assert request.input == expected
        for turn, (message, status) in enumerate([("hi", "completed"), ("bye", "in_progress")], start=1):
            reasoning = m.make_item_reasoning(id=f"rs_turn{turn}")
            call = FunctionCallItem(
                name=ECHO_TOOL_NAME,
                arguments=EchoInput(text=message).model_dump_json(),
                call_id=f"call_{turn}",
                id=f"fc_id_{turn}",
                status=status,
            )
            request = yield [reasoning, call]
            assert isinstance(request.input, list)
            *before, output = request.input
            assert before == [*expected, reasoning, call]
            assert isinstance(output, FunctionCallOutputItem)
            assert output.call_id == call.call_id
            assert json.loads(output.output) == {"echo": message}
            expected = [*before, output]
        yield m.assistant_text("done")

    capture = TextCaptureHandler()
    agent = Agent(tool_provider=mcp_tool_provider_echo, client=mock, handlers=[capture], tool_choice="auto")
    agent.process_message(SystemMessage.text("Use echo."))
    agent.process_message(UserMessage.text("say hi"))

    res = await run_until_text(agent, capture)
    assert res.strip() == "done"


if __name__ == "__main__":
    pytest_bazel.main()
