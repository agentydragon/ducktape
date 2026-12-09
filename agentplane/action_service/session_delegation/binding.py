"""Reviewed configuration for Actions on existing Environments and Sessions."""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field


class SessionDelegationExecutorBinding(BaseModel):
    """An executor that calls the owning APIs under the execution profile selected for the Action."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    kind: Literal["session_delegation"] = "session_delegation"
    description: str = Field(
        min_length=1, max_length=2000, description="Which execution authorities this executor can use."
    )
