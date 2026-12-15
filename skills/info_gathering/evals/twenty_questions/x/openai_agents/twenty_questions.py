"""Twenty Questions eval using the OpenAI Agents SDK with structured guesser tools.

The guesser has tool_choice='required' and uses ask_yes_no_question / guess_answer
tools (which internally invoke the simulator) plus a scratch exec tool.
"""

import asyncio
import logging
from dataclasses import dataclass, field
from typing import Literal

from agents import (
    Agent,
    FunctionTool,
    ModelSettings,
    Runner,
    RunResult,
    ToolCallOutputItem,
    TResponseInputItem,
    function_tool,
)
from fastmcp.client import Client
from mcp.types import TextContent

from skills.info_gathering.evals.twenty_questions.result_types import Correct, Player
from skills.info_gathering.evals.twenty_questions.x.shared.cli import Game, run_comparison
from skills.info_gathering.evals.twenty_questions.x.shared.game_record import GameRecord

logger = logging.getLogger(__name__)

# Allow exec tool calls before game tool calls within one guesser step.
_GUESSER_MAX_TOOL_ROUNDS = 25
# One tool call (answer/correct_answer/invalid_input) + tool result.
_SIMULATOR_MAX_TURNS = 2

_MAX_GAME_STEPS = 200  # Safety cap.


@dataclass
class GameState(GameRecord):
    sim_input: list[TResponseInputItem] = field(default_factory=list)


def _make_exec_tool(mcp_client: Client) -> FunctionTool:
    @function_tool(name_override="exec")
    async def run_exec(cmd: list[str], cwd: str | None = None, timeout_ms: int = 30000) -> str:
        """Run a command in a scratch Docker container."""
        result = await mcp_client.call_tool("exec", {"cmd": cmd, "cwd": cwd, "timeout_ms": timeout_ms})
        return "\n".join(block.text for block in result.content if isinstance(block, TextContent))

    return run_exec


def _run_sim_and_extract(sim_result: RunResult) -> tuple[str | None, bool, bool, str | None]:
    """Extract sim response from Runner result. Returns (response, is_correct, is_invalid, invalid_reason)."""
    sim_response: str | None = None
    is_correct = False
    is_invalid = False
    invalid_reason: str | None = None
    for item in sim_result.new_items:
        if isinstance(item, ToolCallOutputItem):
            output = str(item.output)
            if output == "Correct!":
                is_correct = True
            elif output.startswith("Answered: "):
                sim_response = output.removeprefix("Answered: ")
            elif output.startswith("Invalid: "):
                is_invalid = True
                invalid_reason = output.removeprefix("Invalid: ")
    return sim_response, is_correct, is_invalid, invalid_reason


async def play(game: Game) -> GameRecord:
    state = GameState(turn_limit=game.variant.turn_limit)

    # Simulator tools
    @function_tool
    def answer(response: Literal["yes", "no", "sort_of"]) -> str:
        """Answer the player's yes/no question."""
        return f"Answered: {response}"

    @function_tool
    def correct_answer() -> str:
        """The player correctly guessed the secret."""
        return "Correct!"

    @function_tool
    def invalid_input(reason: str) -> str:
        """The input is not a valid question or guess."""
        return f"Invalid: {reason}"

    simulator_agent = Agent(
        name="simulator",
        instructions=game.variant.sim_prompt(),
        model=game.model,
        tools=[answer, correct_answer, invalid_input],
        model_settings=ModelSettings(tool_choice="required"),
    )

    async def _run_sim(text: str) -> tuple[str | None, bool, bool, str | None]:
        """Run simulator turn, return (response, is_correct, is_invalid, invalid_reason)."""
        sim_result = await Runner.run(
            simulator_agent, input=[*state.sim_input, {"role": "user", "content": text}], max_turns=_SIMULATOR_MAX_TURNS
        )
        state.sim_input = sim_result.to_input_list()
        return _run_sim_and_extract(sim_result)

    # Guesser game tools — invoke simulator inline
    @function_tool(name_override="ask_yes_no_question")
    async def ask_yes_no_question(question: str) -> str:
        """Ask a yes/no question. Uses one turn."""
        state.turn += 1
        state.record(Player.GUESSER, question, "ask_yes_no_question", question=question)
        logger.info("Guesser (turn %d): %s", state.turn, question[:200])

        sim_response, is_correct, is_invalid, invalid_reason = await _run_sim(f"Question: {question}")

        if is_invalid:
            state.invalid_input_count += 1
            state.record(Player.SIMULATOR, invalid_reason or "", "invalid_input", reason=invalid_reason)
            state.turn -= 1
            return invalid_reason or ""

        if is_correct:
            state.record(Player.SIMULATOR, "", "correct_answer")
            state.result = Correct(turns=state.turn)
            return "Correct! You guessed it!"

        if sim_response:
            state.record(Player.SIMULATOR, sim_response, "answer", response=sim_response)
            logger.info("Simulator: %s", sim_response)
            state.check_turn_limit()
            return sim_response

        return "error"

    @function_tool(name_override="guess_answer")
    async def guess_answer(answer_text: str) -> str:
        """Guess the secret answer. Uses one turn."""
        state.turn += 1
        state.record(Player.GUESSER, answer_text, "guess_answer", answer=answer_text)
        logger.info("Guesser (turn %d) guesses: %s", state.turn, answer_text[:200])

        sim_response, is_correct, _, _ = await _run_sim(f"My answer is: {answer_text}")

        if is_correct:
            state.record(Player.SIMULATOR, "", "correct_answer")
            state.result = Correct(turns=state.turn)
            return "Correct! You guessed it!"

        if sim_response:
            state.record(Player.SIMULATOR, sim_response, "answer", response=sim_response)
            logger.info("Simulator: %s", sim_response)
            state.check_turn_limit()
            return sim_response

        return "no"

    async with Client(game.exec_server) as mcp_client:
        guesser_agent = Agent(
            name="guesser",
            instructions=game.guesser_system,
            model=game.model,
            tools=[ask_yes_no_question, guess_answer, _make_exec_tool(mcp_client)],
            model_settings=ModelSettings(tool_choice="required"),
        )

        guesser_input: str | list[TResponseInputItem] = game.variant.first_user_message()

        for _ in range(_MAX_GAME_STEPS):
            if state.result is not None:
                break

            guesser_result = await Runner.run(guesser_agent, input=guesser_input, max_turns=_GUESSER_MAX_TOOL_ROUNDS)
            guesser_input = guesser_result.to_input_list()

    return state


def main() -> None:
    asyncio.run(
        run_comparison(framework="openai_agents", description="Twenty Questions (OpenAI Agents SDK)", play=play)
    )


if __name__ == "__main__":
    main()
