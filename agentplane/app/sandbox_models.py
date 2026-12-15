"""Configuration schemas shared by preset configuration and deployment rendering."""

from __future__ import annotations

from typing import Annotated

from pydantic import BaseModel, ConfigDict, Field, StringConstraints

# Mirrors the one-minute minimum enforced by EnvironmentService.
MIN_IDLE_SUSPEND_AFTER_SECONDS = 60

InboxTag = Annotated[str, StringConstraints(min_length=1, max_length=63)]


class NewSandboxDefaults(BaseModel):
    """Initial lifecycle policies the operator may change on the Sandbox creation form."""

    model_config = ConfigDict(extra="forbid")

    wake_on_send: bool = Field(default=False, description="Whether the form starts with wake on message on.")
    idle_suspend_after_seconds: int | None = Field(
        default=None,
        ge=MIN_IDLE_SUSPEND_AFTER_SECONDS,
        description="The idle suspension time the form starts with; null starts it at never.",
    )
