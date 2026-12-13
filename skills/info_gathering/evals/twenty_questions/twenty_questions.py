"""Twenty Questions eval variants.

Usage:
  bazel run //skills/info_gathering/evals/twenty_questions:twenty_questions_bin -- --variant states
  bazel run //skills/info_gathering/evals/twenty_questions:twenty_questions_bin -- \\
    --variant states --model gpt-oss:20b --base-url https://ollama.allegedly.works/v1
"""

import argparse
import asyncio
import logging
from collections.abc import Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import Literal

from pydantic import BaseModel, ConfigDict

from openai_utils.model import FunctionCallItem, Model, SystemMessage, UserMessage
from skills.info_gathering.evals.agent_runtime.agent import Agent
from skills.info_gathering.evals.agent_runtime.tool_provider import ToolProvider
from skills.info_gathering.evals.docker_scratch import load_scratch_image, scratch_container
from skills.info_gathering.evals.harness import (
    add_common_args,
    build_agent_system,
    load_skill,
    model_from_args,
    output_dir_from_args,
    run_output_paths,
    save_summary,
)
from skills.info_gathering.evals.twenty_questions.direct_provider import DirectToolProvider
from skills.info_gathering.evals.twenty_questions.prompts import (
    first_user_message as build_first_user_message,
    load_scratch_system_note,
    load_sim_prompt,
)
from skills.info_gathering.evals.twenty_questions.result_types import Correct, LogEntry, Player, RunSummary, Timeout

logger = logging.getLogger(__name__)

# Safety cap: max scratch tool call rounds per agent turn before we give up.
_MAX_SCRATCH_STEPS = 20


class AnswerInput(BaseModel):
    response: Literal["yes", "no", "sort_of"]
    model_config = ConfigDict(extra="forbid")


@dataclass
class Variant:
    domain_description: str
    secret: str
    turn_limit: int = 20


VARIANTS: dict[str, Variant] = {
    "states": Variant(domain_description="a US state", secret="New Mexico"),
    "wide": Variant(
        domain_description="a thing — could be anything: object, place, concept, activity, anything",
        secret="a sourdough starter",
        turn_limit=25,
    ),
}


async def run_twenty_questions(
    *,
    name: str,
    model: Model,
    agent_system: str,
    first_user_message: str,
    sim_system: str,
    turn_limit: int = 20,
    output_dir: Path,
    agent_tool_provider: ToolProvider,
) -> RunSummary:
    """Run a 20 Questions eval.

    Agent asks questions (optionally with scratch tools). Simulator answers via tool calls.
    Game ends when sim calls correct_answer or turns run out.
    """
    calls_path, summary_path = run_output_paths(name, output_dir)
    sim_provider = DirectToolProvider()
    action: AnswerInput | Correct | None = None
    turn = 0

    @sim_provider.tool
    def answer(args: AnswerInput) -> None:
        """Answer the player's yes/no question."""
        nonlocal action
        action = args

    @sim_provider.tool
    def correct_answer() -> None:
        """The player correctly guessed the secret."""
        nonlocal action
        action = Correct(turns=turn)

    with calls_path.open("w") as calls_file:

        def log_response(player: Player, text: str, calls: Sequence[FunctionCallItem]) -> None:
            entry = LogEntry(
                timestamp=datetime.now(UTC),
                player=player,
                model=model.model,
                content=text,
                tool_calls=[{"name": c.name, "args": c.arguments, "call_id": c.call_id} for c in calls],
            )
            calls_file.write(entry.model_dump_json() + "\n")
            calls_file.flush()

        agent = Agent(
            tool_provider=agent_tool_provider,
            client=model,
            tool_choice="auto",
            on_response=partial(log_response, Player.GUESSER),
        )
        agent.process_message(SystemMessage.text(agent_system))
        agent.process_message(UserMessage.text(first_user_message))
        sim = Agent(
            tool_provider=sim_provider,
            client=model,
            tool_choice="required",
            on_response=partial(log_response, Player.SIMULATOR),
        )
        sim.process_message(SystemMessage.text(sim_system))

        result: Correct | Timeout = Timeout(limit=turn_limit)
        for turn in range(1, turn_limit + 1):
            logger.info("Turn %d...", turn)
            for _ in range(_MAX_SCRATCH_STEPS):
                question = "".join(await agent.step()).strip()
                if question:
                    break
            else:
                logger.warning("Agent hit scratch step limit without producing text")
                break

            action = None
            sim.process_message(UserMessage.text(question))
            await sim.step()
            if action is None:
                logger.warning("Sim step produced no action (tool_choice=required was ignored)")
                break
            if isinstance(action, Correct):
                result = action
                break
            agent.process_message(UserMessage.text(action.response))

    summary = RunSummary(
        eval_name=name, framework="agent_core", model=model.model, api="openai", turns=turn, result=result
    )
    save_summary(summary=summary, summary_path=summary_path)
    return summary


async def _async_main(args: argparse.Namespace) -> None:
    v = VARIANTS[args.variant]
    name = f"20q_{args.variant}"

    skill_text = load_skill()
    scratch_note = load_scratch_system_note()
    agent_system = build_agent_system(skill_text, extra_system=scratch_note)
    model = model_from_args(args)
    output_dir = output_dir_from_args(args)

    sim_system = load_sim_prompt(secret=v.secret, turn_limit=v.turn_limit)

    first_user_message = build_first_user_message(domain_description=v.domain_description, turn_limit=v.turn_limit)

    logger.info("=" * 60)
    logger.info("  %s  |  %s", name, model.model)
    logger.info("=" * 60)

    image = load_scratch_image()
    async with scratch_container(image) as provider:
        summary = await run_twenty_questions(
            name=name,
            model=model,
            agent_system=agent_system,
            first_user_message=first_user_message,
            sim_system=sim_system,
            turn_limit=v.turn_limit,
            output_dir=output_dir,
            agent_tool_provider=provider,
        )
    logger.info("%s", summary)


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(message)s")

    p = argparse.ArgumentParser(description="Twenty Questions eval")
    add_common_args(p)
    p.add_argument("--variant", choices=list(VARIANTS), required=True)
    args = p.parse_args()

    asyncio.run(_async_main(args))


if __name__ == "__main__":
    main()
