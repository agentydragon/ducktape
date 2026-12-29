"""Exact Environment identity shared by integration test helpers."""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field


class EnvironmentIdentity(BaseModel):
    """The exact Environment and expected credential used for a Runtime launch."""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    control_uri: str = Field(min_length=1)
    name: str = Field(min_length=1)
    uid: str = Field(min_length=1)
