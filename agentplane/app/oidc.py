"""The app's session cookie names and the OIDC credentials supplied by Secret inputs."""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field

SECURE_COOKIE = "__Host-agentplane_session"
INSECURE_COOKIE = "agentplane_session"


class OIDCSecretInputs(BaseModel):
    """Credential fields supplied by the runtime Secret inputs, never the settings file."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    client_id: str = Field(min_length=1)
    client_secret: str = Field(min_length=1)
    session_secret: str = Field(min_length=1)
