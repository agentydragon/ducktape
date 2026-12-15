"""Twenty Questions eval using PydanticAI with structured guesser tools.

The guesser uses ask_yes_no_question and guess_answer tools (which internally
invoke the simulator) plus an optional exec tool for scratch computation.
"""

import asyncio
import logging
from dataclasses import dataclass
from typing import Literal

from pydantic import BaseModel
from pydantic_ai import Agent
from pydantic_ai.mcp import MCPToolset
from pydantic_ai.messages import ModelMessage
from pydantic_ai.result import RunContext
from pydantic_ai.toolsets import AbstractToolset
from pydantic_ai.toolsets.function import FunctionToolset

from skills.info_gathering.evals.twenty_questions.result_types import Correct, Player
from skills.info_gathering.evals.twenty_questions.x.shared.cli import Game, run_comparison
from skills.info_gathering.evals.twenty_questions.x.shared.game_record import GameRecord

logger = logging.getLogger(__name__)


# -- Simulator output types --


class SimAnswer(BaseModel):
    """The simulator answers a yes/no question."""

    response: Literal["yes", "no", "sort_of"]


class SimCorrectAnswer(BaseModel):
    """The simulator confirms the guesser's answer is correct."""


class SimInvalidInput(BaseModel):
    """The simulator rejects invalid input."""

    reason: str


SimAction = SimAnswer | SimCorrectAnswer | SimInvalidInput


# -- Agent construction --

guesser_agent: Agent[None, str] = Agent(defer_model_check=True)

sim_agent: Agent[None, SimAction] = Agent(
    defer_model_check=True, output_type=[SimAnswer, SimCorrectAnswer, SimInvalidInput]
)


@dataclass
class GameState(GameRecord):
    sim_history: list[ModelMessage] | None = None


def _build_game_toolset(*, state: GameState, model_id: str | None, sim_instructions: str) -> FunctionToolset[None]:
    """Build a FunctionToolset with ask_yes_no_question and guess_answer tools."""
    toolset: FunctionToolset[None] = FunctionToolset()

    async def _run_sim(text: str) -> SimAction:
        """Invoke the simulator for one turn."""
        sim_run = await sim_agent.run(
            text, model=model_id, message_history=state.sim_history, instructions=sim_instructions
        )
        state.sim_history = sim_run.all_messages()
        return sim_run.output

    @toolset.tool
    async def ask_yes_no_question(ctx: RunContext[None], /, question: str) -> str:
        """Ask a yes/no question. Uses one turn."""
        state.turn += 1
        state.record(Player.GUESSER, question, "ask_yes_no_question", question=question)
        logger.info("Guesser (turn %d): %s", state.turn, question[:200])

        action = await _run_sim(f"Question: {question}")

        if isinstance(action, SimInvalidInput):
            state.invalid_input_count += 1
            state.record(Player.SIMULATOR, action.reason, "invalid_input", reason=action.reason)
            state.turn -= 1  # Refund the turn.
            return action.reason

        if isinstance(action, SimAnswer):
            state.record(Player.SIMULATOR, action.response, "answer", response=action.response)
            logger.info("Simulator: %s", action.response)
            state.check_turn_limit()
            return action.response

        if isinstance(action, SimCorrectAnswer):
            state.record(Player.SIMULATOR, "", "correct_answer")
            state.result = Correct(turns=state.turn)
            logger.info("Correct answer on turn %d!", state.turn)
            return "Correct! You guessed it!"

        return "error"

    @toolset.tool
    async def guess_answer(ctx: RunContext[None], /, answer: str) -> str:
        """Guess the secret answer. Uses one turn."""
        state.turn += 1
        state.record(Player.GUESSER, answer, "guess_answer", answer=answer)
        logger.info("Guesser (turn %d) guesses: %s", state.turn, answer[:200])

        action = await _run_sim(f"My answer is: {answer}")

        if isinstance(action, SimCorrectAnswer):
            state.record(Player.SIMULATOR, "", "correct_answer")
            state.result = Correct(turns=state.turn)
            logger.info("Correct answer on turn %d!", state.turn)
            return "Correct! You guessed it!"

        if isinstance(action, SimAnswer):
            state.record(Player.SIMULATOR, action.response, "answer", response=action.response)
            logger.info("Simulator: %s", action.response)
            state.check_turn_limit()
            return action.response  # "no" for wrong guess

        if isinstance(action, SimInvalidInput):
            state.invalid_input_count += 1
            state.record(Player.SIMULATOR, action.reason, "invalid_input", reason=action.reason)
            state.turn -= 1
            return action.reason

        return "no"

    return toolset


_MAX_RUNS = 200  # Safety cap.


async def run_game_loop(
    *,
    model_id: str | None,
    guesser_instructions: str,
    sim_instructions: str,
    opening: str,
    turn_limit: int,
    guesser_toolsets: list[AbstractToolset[None]] | None = None,
) -> GameRecord:
    state = GameState(turn_limit=turn_limit)

    game_toolset = _build_game_toolset(state=state, model_id=model_id, sim_instructions=sim_instructions)
    all_toolsets: list[AbstractToolset[None]] = [game_toolset]
    if guesser_toolsets:
        all_toolsets.extend(guesser_toolsets)

    guesser_history: list[ModelMessage] | None = None

    for _ in range(_MAX_RUNS):
        if state.result is not None:
            break

        guesser_run = await guesser_agent.run(
            opening if guesser_history is None else "",
            model=model_id,
            message_history=guesser_history,
            instructions=guesser_instructions,
            toolsets=all_toolsets,
            # No tool_choice=required — PydanticAI's run() needs the model to
            # produce text output to terminate. The game tools are regular tools
            # that the model calls voluntarily.
        )
        guesser_history = guesser_run.all_messages()

    return state


async def play(game: Game) -> GameRecord:
    return await run_game_loop(
        model_id=f"{game.api}:{game.model}",
        guesser_instructions=game.guesser_system,
        sim_instructions=game.variant.sim_prompt(),
        opening=game.variant.first_user_message(),
        turn_limit=game.variant.turn_limit,
        guesser_toolsets=[MCPToolset(game.exec_server)],
    )


def main() -> None:
    asyncio.run(run_comparison(framework="pydantic_ai", description="Twenty Questions eval (PydanticAI)", play=play))


if __name__ == "__main__":
    main()
