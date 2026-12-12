"""Reviewed executor binding for Environment Actions."""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

SERVICE_PROFILE_PEERS = {name: {"environment_service"} for name in ("list", "get", "resume")}


class EnvironmentsExecutorBinding(BaseModel):
    """An executor that calls the owning Environment API under the Action's selected profile."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    kind: Literal["environments"] = "environments"
    description: str = Field(
        min_length=1, max_length=2000, description="Which execution authorities this executor can use."
    )
