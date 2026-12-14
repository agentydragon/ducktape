"""Tests for the Twenty Questions PydanticAI implementation.

Uses FunctionModel to mock only the LLM behavior. The guesser model produces
game tool calls (ask_yes_no_question/guess_answer), then text to end the run().
The simulator model produces output tool calls (SimAnswer/SimCorrectAnswer).
All real game logic, state management, and tool execution runs unmodified.
"""

import sys
from collections.abc import Iterator
from functools import partial
from pathlib import Path

import pytest
import pytest_bazel
from pydantic_ai import models
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart, ToolCallPart, ToolReturnPart, UserPromptPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

from devinfra.oci.oci import load_oci_image
from skills.info_gathering.evals.twenty_questions.result_types import Correct, LogEntry, Player, RunSummary, Timeout
from skills.info_gathering.evals.twenty_questions.x.pydantic_ai.twenty_questions import (
    guesser_agent,
    main,
    run_game_loop,
    sim_agent,
)
from skills.info_gathering.evals.twenty_questions.x.shared import cli
from third_party.containers import python_3_14_slim

models.ALLOW_MODEL_REQUESTS = False


def _guesser_model(actions: list[tuple[str, dict[str, object]]]) -> FunctionModel:
    """Return a FunctionModel that calls game tools then produces text.

    Each action is a tool call. After each tool call is executed by PydanticAI,
    the model is called again — it produces text to end the run(). The outer
    game loop then calls run() again for the next action.
    """
    it: Iterator[tuple[str, dict[str, object]]] = iter(actions)
    pending_tool: tuple[str, dict[str, object]] | None = None

    def handler(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        nonlocal pending_tool
        if pending_tool is not None:
            # Previous tool was executed — produce text to end this run().
            pending_tool = None
            return ModelResponse(parts=[TextPart(content="continuing")])
        try:
            tool_name, args = next(it)
            pending_tool = (tool_name, args)
            return ModelResponse(parts=[ToolCallPart(tool_name=tool_name, args=args)])
        except StopIteration:
            return ModelResponse(parts=[TextPart(content="done")])

    return FunctionModel(handler)


def _sim_model(actions: list[tuple[str, dict[str, object]]]) -> FunctionModel:
    """Return a FunctionModel producing successive output-tool calls."""
    it: Iterator[tuple[str, dict[str, object]]] = iter(actions)

    def handler(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        type_name, args = next(it)
        tool = next(t for t in info.output_tools if t.name.endswith(type_name))
        return ModelResponse(parts=[ToolCallPart(tool_name=tool.name, args=args)])

    return FunctionModel(handler)


async def test_correct_on_turn_2():
    """Agent asks a question then guesses correctly on turn 2."""
    guesser_fm = _guesser_model(
        [("ask_yes_no_question", {"question": "Is it a state?"}), ("guess_answer", {"answer": "New Mexico"})]
    )
    sim_fm = _sim_model([("SimAnswer", {"response": "yes"}), ("SimCorrectAnswer", {})])

    with guesser_agent.override(model=guesser_fm), sim_agent.override(model=sim_fm):
        record = await run_game_loop(
            model_id="test",
            guesser_instructions="You are a helpful assistant.",
            sim_instructions="The secret is: New Mexico",
            opening="Play 20 Questions. I'm thinking of a US state.",
            turn_limit=10,
        )

    result = record.finish()
    assert isinstance(result, Correct)
    assert result.turns == 2
    assert record.turn == 2


async def test_timeout():
    """3-turn game with no correct guess -> Timeout."""
    guesser_fm = _guesser_model(
        [
            ("ask_yes_no_question", {"question": "Is it alive?"}),
            ("ask_yes_no_question", {"question": "Is it big?"}),
            ("ask_yes_no_question", {"question": "Is it a tool?"}),
        ]
    )
    sim_fm = _sim_model(
        [("SimAnswer", {"response": "no"}), ("SimAnswer", {"response": "yes"}), ("SimAnswer", {"response": "no"})]
    )

    with guesser_agent.override(model=guesser_fm), sim_agent.override(model=sim_fm):
        record = await run_game_loop(
            model_id="test",
            guesser_instructions="You are a helpful assistant.",
            sim_instructions="The secret is: wrench",
            opening="Play 20 Questions.",
            turn_limit=3,
        )

    result = record.finish()
    assert isinstance(result, Timeout)
    assert result.limit == 3
    assert record.turn == 3


async def test_log_entries_contain_tool_calls():
    """Log entries record the structured tool call for the simulator action."""
    guesser_fm = _guesser_model([("ask_yes_no_question", {"question": "Is it red?"})])
    sim_fm = _sim_model([("SimCorrectAnswer", {})])

    with guesser_agent.override(model=guesser_fm), sim_agent.override(model=sim_fm):
        record = await run_game_loop(
            model_id="test",
            guesser_instructions="You are a helpful assistant.",
            sim_instructions="The secret is: rose",
            opening="Play 20 Questions.",
            turn_limit=10,
        )

    result = record.finish()
    assert isinstance(result, Correct)
    guesser_entries = [e for e in record.log_entries if e.player == Player.GUESSER]
    sim_entries = [e for e in record.log_entries if e.player == Player.SIMULATOR]
    assert len(guesser_entries) >= 1
    assert len(sim_entries) >= 1
    assert sim_entries[0].tool_calls[0]["name"] == "correct_answer"


def test_comparison_cli(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """Play a scripted game with the skill mounted in a real scratch container."""
    image = load_oci_image(python_3_14_slim.LAYOUT_RLOCATION)
    monkeypatch.setattr(cli, "scratch_exec_server", partial(cli.scratch_exec_server, image=image))
    monkeypatch.setattr(sys, "argv", ["20q", "--variant", "states", "--model", "test", "--output-dir", str(tmp_path)])

    def guesser(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
        assert any(t.name == "exec" for t in info.function_tools)
        last = messages[-1].parts[-1]
        if isinstance(last, UserPromptPart):
            cmd = ["sh", "-c", "test -s /skill/SKILL.md && test ! -w /skill/SKILL.md && echo skill-mounted"]
            return ModelResponse(parts=[ToolCallPart(tool_name="exec", args={"cmd": cmd, "timeout_ms": 5000})])
        assert isinstance(last, ToolReturnPart)
        if last.tool_name == "exec":
            assert "skill-mounted" in str(last.content)
            return ModelResponse(parts=[ToolCallPart(tool_name="guess_answer", args={"answer": "New Mexico"})])
        return ModelResponse(parts=[TextPart(content="done")])

    simulator = _sim_model([("SimCorrectAnswer", {})])
    with guesser_agent.override(model=FunctionModel(guesser)), sim_agent.override(model=simulator):
        main()

    (summary,) = tmp_path.glob("20q_states_*_summary.json")
    result = RunSummary.model_validate_json(summary.read_text())
    assert (result.framework, result.api, result.model) == ("pydantic_ai", "openai", "test")
    assert result.result == Correct(turns=1)
    (calls,) = tmp_path.glob("20q_states_*_calls.jsonl")
    assert [LogEntry.model_validate_json(line).tool_calls[0]["name"] for line in calls.read_text().splitlines()] == [
        "guess_answer",
        "correct_answer",
    ]


if __name__ == "__main__":
    pytest_bazel.main()
