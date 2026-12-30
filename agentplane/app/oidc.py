"""The OIDC credentials supplied by Secret inputs."""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field


class OIDCSecretInputs(BaseModel):
    """Credential fields supplied by the runtime Secret inputs, never the settings file."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    client_id: str = Field(min_length=1)
    client_secret: str = Field(min_length=1)
    session_secret: str = Field(min_length=1)
