"""CLI, scratch workspace and output files for the Python framework comparisons."""

import argparse
import logging
from collections.abc import Awaitable, Callable
from dataclasses import dataclass

from mcp_infra.exec.docker.server import ContainerExecServer
from mcp_infra.exec.docker.types import BindMount
from skills.eval_infra.docker_exec import scratch_exec_server
from skills.eval_infra.eval_sandbox import SKILL_PATH
from skills.eval_infra.skill_staging import stage_skill
from skills.info_gathering.evals.harness import output_dir_from_args, run_output_paths, save_summary
from skills.info_gathering.evals.twenty_questions.prompts import (
    VARIANTS,
    Variant,
    build_guesser_system,
    comparison_variant,
)
from skills.info_gathering.evals.twenty_questions.result_types import RunSummary
from skills.info_gathering.evals.twenty_questions.x.shared.game_record import GameRecord, write_transcript
from skills.info_gathering.info_gathering_skill_spec import SPEC as INFO_GATHERING_SKILL_SPEC

logger = logging.getLogger(__name__)

DEFAULT_MODELS: dict[str, str] = {"openai": "gpt-4o-mini", "anthropic": "claude-haiku-4-5-20251001"}


def add_common_args(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("--variant", choices=list(VARIANTS), required=True)
    parser.add_argument("--model", default=None, help="Model name (default depends on --api)")
    parser.add_argument("--api", choices=list(DEFAULT_MODELS), default="openai", help="API provider")
    parser.add_argument("--output-dir", default=None, help="Output directory")


def resolve_args(args: argparse.Namespace) -> None:
    """Fill in defaults that depend on other arguments."""
    if args.model is None:
        args.model = DEFAULT_MODELS[args.api]


@dataclass(frozen=True)
class Game:
    api: str
    model: str
    variant: Variant
    guesser_system: str
    exec_server: ContainerExecServer


async def run_comparison(*, framework: str, description: str, play: Callable[[Game], Awaitable[GameRecord]]) -> None:
    """Run a Python framework comparison with the skill mounted in the scratch container."""
    logging.basicConfig(level=logging.INFO, format="%(message)s")
    parser = argparse.ArgumentParser(description=description)
    add_common_args(parser)
    args = parser.parse_args()
    resolve_args(args)

    name = f"20q_{args.variant}"
    output_dir = output_dir_from_args(args)
    staged = stage_skill(INFO_GATHERING_SKILL_SPEC, output_dir / "skill_extract")
    skill_bind = BindMount(host_path=staged.files_path.resolve(), container_path=SKILL_PATH, mode="ro")
    logger.info("%s  |  %s  |  %s (%s)", name, args.model, args.api, framework)

    async with scratch_exec_server(binds=[skill_bind]) as server:
        calls_path, summary_path = run_output_paths(name, output_dir)
        game = Game(
            api=args.api,
            model=args.model,
            variant=comparison_variant(args.variant),
            guesser_system=build_guesser_system(skill=staged.md_text),
            exec_server=server,
        )
        record = await play(game)
        summary = RunSummary(
            eval_name=name,
            framework=framework,
            model=game.model,
            api=game.api,
            turns=record.turn,
            result=record.finish(),
            invalid_input_count=record.invalid_input_count,
        )
        write_transcript(calls_path, record.log_entries)
        save_summary(summary=summary, summary_path=summary_path)
    logger.info("%s", summary)
