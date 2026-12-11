"""Authoring schema for the Identity provider's deployment settings (`cmd/provider/config.go` reads it)."""

from typing import ClassVar, Self

from pydantic import BaseModel, ConfigDict, Field, model_validator

from agentplane.net.peertls.config import (
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    SANDBOX_CONTROLLER_URI,
    ClientTLS,
    PolicyServicePeer,
)


class EnvironmentServicePeer(BaseModel):
    """EnvironmentService over mutual TLS with the provider's SVID."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    target: str = Field(min_length=1)
    tls: ClientTLS

    @model_validator(mode="after")
    def _mutual_tls_to_environments(self) -> Self:
        if self.tls.server_uri != SANDBOX_CONTROLLER_URI:
            raise ValueError(f"environment_service.tls.server_uri must be {SANDBOX_CONTROLLER_URI!r}")
        return self


class Settings(BaseModel):
    """Complete non-secret settings authored in the required YAML file."""

    config_file_env: ClassVar[str] = "CROSSPLANE_PROVIDER_AGENTPLANE_CONFIG_FILE"
    model_config = ConfigDict(extra="forbid", frozen=True)

    policy_service: PolicyServicePeer
    standing_workload_registrations: bool = False
    environment_service: EnvironmentServicePeer | None = Field(
        default=None,
        exclude_if=lambda value: value is None,
        description="Where EnvironmentTemplate declarations are written; without it the provider skips them.",
    )

    @model_validator(mode="after")
    def _client_is_the_provider(self) -> Self:
        self.policy_service.tls.validate_caller(None, CROSSPLANE_PROVIDER_AGENTPLANE_URI)
        if self.environment_service is not None:
            self.environment_service.tls.validate_caller(None, CROSSPLANE_PROVIDER_AGENTPLANE_URI)
        return self
