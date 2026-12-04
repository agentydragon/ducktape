"""Authoring schema for the Identity provider's deployment settings (`cmd/provider/config.go` reads it)."""

from typing import ClassVar, Self

from pydantic import BaseModel, ConfigDict, model_validator

from agentplane.net.peertls.config import CROSSPLANE_PROVIDER_AGENTPLANE_URI, PolicyServicePeer


class Settings(BaseModel):
    """Complete non-secret settings authored in the required YAML file."""

    config_file_env: ClassVar[str] = "CROSSPLANE_PROVIDER_AGENTPLANE_CONFIG_FILE"
    model_config = ConfigDict(extra="forbid", frozen=True)

    policy_service: PolicyServicePeer
    standing_workload_registrations: bool = False

    @model_validator(mode="after")
    def _client_is_the_provider(self) -> Self:
        self.policy_service.tls.validate_caller(None, CROSSPLANE_PROVIDER_AGENTPLANE_URI)
        return self
