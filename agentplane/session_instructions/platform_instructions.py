"""Render the deployment-wide platform instructions every Session starts with."""

from enum import StrEnum

from jinja2 import StrictUndefined, Template
from python.runfiles import Runfiles

PLATFORM_INSTRUCTIONS_TEMPLATE = "ducktape/agentplane/session_instructions/platform_instructions.j2"


class SessionRuntime(StrEnum):
    NATIVE_HARNESS = "native_harness"
    CENTRAL_SAMPLER = "central_sampler"


def render_platform_instructions(*, session_runtime: SessionRuntime) -> str:
    """Render the shared instructions for the selected Session runtime."""
    template = Template(
        (Runfiles.CreateOrRaise().root() / PLATFORM_INSTRUCTIONS_TEMPLATE).read_text(encoding="utf-8"),
        undefined=StrictUndefined,
    )
    return str(template.render(session_runtime=session_runtime)).strip()
