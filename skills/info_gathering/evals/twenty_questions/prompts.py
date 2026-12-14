"""Game variants and shared prompt templates for Twenty Questions."""

from dataclasses import dataclass, replace

from pydantic import TypeAdapter
from python.runfiles import Runfiles

from skills.eval_infra.eval_prompt import compose_system_prompt

_GAME_DIR = "ducktape/skills/info_gathering/evals/twenty_questions"

_BASE_GUESSER_PREAMBLE = (
    "You are playing 20 Questions. Your goal is to identify the secret in as few questions as possible."
)


def _read(name: str) -> str:
    return (Runfiles.CreateOrRaise().root() / _GAME_DIR / name).read_text()


@dataclass(frozen=True)
class Variant:
    domain_description: str
    secret: str
    turn_limit: int
    python_comparison_turn_limit: int | None = None

    def sim_prompt(self) -> str:
        return _read("sim.txt").format(secret=self.secret, turn_limit=self.turn_limit)

    def first_user_message(self) -> str:
        return (
            _read("first_user_message.txt")
            .strip()
            .format(domain_description=self.domain_description, turn_limit=self.turn_limit)
        )


VARIANTS = TypeAdapter(dict[str, Variant]).validate_json(_read("variants.json"))


def comparison_variant(name: str) -> Variant:
    """Preserve the Python framework comparison's longer game budget from #1016."""
    variant = VARIANTS[name]
    if variant.python_comparison_turn_limit is not None:
        return replace(variant, turn_limit=variant.python_comparison_turn_limit)
    return variant


def load_scratch_system_note() -> str:
    return _read("scratch_system_note.txt").strip()


def build_guesser_system(*, skill: str) -> str:
    """Compose the guesser's system prompt: preamble + skill block + exec note + game-tools note.

    The TQ guesser always has an `exec` container with the skill mounted at
    `SKILL_PATH` (`compose_system_prompt` appends the generic exec-tool
    description and the skill files-path note) plus the
    `ask_yes_no_question` / `guess_answer` game tools (this function appends
    `load_scratch_system_note()` as tool guidance).
    """
    return compose_system_prompt(
        preamble=_BASE_GUESSER_PREAMBLE, skill_md=skill, tool_guidance=load_scratch_system_note()
    )
