"""Authoring schema for the Go Sandbox Controller's deployment settings."""

from __future__ import annotations

from pathlib import Path
from typing import ClassVar, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, model_validator

from agentplane.identity.auth.delegation import ServiceDelegation
from agentplane.identity.auth.listener import Listener
from agentplane.net.peertls.config import (
    SANDBOX_CONTROLLER_URI,
    ClientTLS,
    PolicyServicePeer,
    Security,
    ServiceSPIFFEID,
)
from agentplane.sandboxes.runtimeconfig.model_catalog import Catalog


class RuntimeProxy(BaseModel):
    model_config = ConfigDict(extra="forbid")
    runner_security: Security
    readers: tuple[ServiceSPIFFEID, ...] = ()
    session_callers: tuple[ServiceSPIFFEID, ...] = ()
    controller_callers: tuple[ServiceSPIFFEID, ...] = ()
    executor_callers: tuple[ServiceSPIFFEID, ...] = ()

    @model_validator(mode="after")
    def file_credentials(self) -> Self:
        if self.runner_security.mode == "mtls" and self.runner_security.tls.workload_api_socket is not None:
            raise ValueError("Runtime proxy runner_security requires file-backed client credentials")
        return self


class ResourceMetrics(BaseModel):
    """Optional Prometheus-compatible instant-query endpoint."""

    model_config = ConfigDict(extra="forbid")
    url: str = Field(min_length=1)
    request_timeout_seconds: int = Field(ge=1, le=30)
    max_sample_age_seconds: int = Field(ge=1, le=300)


class EnvironmentService(BaseModel):
    """Every-replica RPC settings, enabled only after the accepting image is pinned."""

    model_config = ConfigDict(extra="forbid")
    rpc: Listener
    policy_namespace: str = Field(min_length=1)
    service_readers: tuple[ServiceSPIFFEID, ...] = ()
    service_managers: tuple[ServiceSPIFFEID, ...] = ()
    service_launchers: tuple[ServiceSPIFFEID, ...] = ()
    service_operators: tuple[ServiceSPIFFEID, ...] = ()
    actions_service_methods: tuple[str, ...] = Field(
        default=(),
        exclude_if=lambda value: not value,
        description="Exact EnvironmentService RPCs admitted for Action Service execution profiles.",
    )
    # Service requesters automatic wake accepts, in WakeEnvironment and in read-only eligibility.
    wake_service_callers: tuple[ServiceSPIFFEID, ...] = ()
    wake_executors: tuple[ServiceSPIFFEID, ...] = Field(
        default=(),
        exclude_if=lambda value: not value,
        description="Exact service SVIDs that may call WakeEnvironment after reserving their own wake budget.",
    )
    service_delegation: ServiceDelegation | None = None
    runtime_proxy: RuntimeProxy | None = Field(default=None, exclude_if=lambda value: value is None)
    resource_metrics: ResourceMetrics | None = Field(default=None, exclude_if=lambda value: value is None)
    runtime_catalog: Catalog | None = None
    template_writers: tuple[ServiceSPIFFEID, ...] = Field(
        default=(),
        exclude_if=lambda value: not value,
        description="Exact service SVIDs that may read and write templates through the template RPCs.",
    )

    @model_validator(mode="after")
    def authentication(self) -> Self:
        if not any(method.mode == "spiffe" for method in self.rpc.auth):
            raise ValueError("EnvironmentService rpc.auth must include spiffe")
        if not set(self.actions_service_methods) <= {
            "/agentplane.environments.v1.EnvironmentService/ListEnvironments",
            "/agentplane.environments.v1.EnvironmentService/GetEnvironment",
            "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment",
        }:
            raise ValueError("actions_service_methods must be delegatable EnvironmentService methods")
        if len(set(self.actions_service_methods)) != len(self.actions_service_methods):
            raise ValueError("actions_service_methods must not contain duplicates")
        if self.service_delegation is not None:
            allowed = {
                "/agentplane.environments.v1.EnvironmentService/ListEnvironments",
                "/agentplane.environments.v1.EnvironmentService/WatchEnvironments",
                "/agentplane.environments.v1.EnvironmentService/GetEnvironment",
                "/agentplane.environments.v1.EnvironmentService/WatchEnvironment",
                "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment",
            }
            if not set(self.service_delegation.methods) <= allowed:
                raise ValueError("service_delegation methods must be delegatable EnvironmentService methods")
        return self


class IdentityClaimsDisabled(BaseModel):
    """The Sandbox Controller makes no claim call; it takes no limits."""

    model_config = ConfigDict(extra="forbid")
    mode: Literal["disabled"]


class IdentityClaimsEnabled(BaseModel):
    """Sandboxes claim the Identities they name through PolicyService."""

    model_config = ConfigDict(extra="forbid")
    mode: Literal["enabled"]
    request_timeout_s: int = Field(gt=0, description="Bounds each claim call and a whole claim sync.")
    sync_interval_s: int = Field(gt=0, description="Period of the claim sync that repairs drift.")


class RecordStore(BaseModel):
    """The Environments database: the templates Sandboxes name, and every Sandbox record."""

    model_config = ConfigDict(extra="forbid")
    database_max_connections: int = Field(ge=1, le=100, description="Bounds the database pool.")


class Settings(BaseModel):
    """Static deployment configuration read from the Controller's required YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE"
    database_url_env: ClassVar[str] = "AGENTPLANE_ENVIRONMENTS_DATABASE_URL"
    model_config = ConfigDict(extra="forbid")

    runner_gateway_tls: ClientTLS | None = None
    runner_security: Security
    environment_service: EnvironmentService | None = Field(default=None, exclude_if=lambda value: value is None)
    policy_service: PolicyServicePeer = Field(
        description="Where the reconciler and EnvironmentService follow Identities through PolicyService."
    )

    identity_claims: IdentityClaimsDisabled | IdentityClaimsEnabled = Field(
        discriminator="mode",
        description="Whether Sandboxes claim the Identities they name, so PolicyService refuses to delete them. "
        "Required; enabled mode registers claims through PolicyService.",
    )
    namespace: str = Field(
        min_length=1, description="Namespace where the Sandboxes, their templates, Pods and state PVCs live."
    )
    metrics_bind_address: str = Field(default=":8080", min_length=1, description="Where Prometheus metrics are served.")
    health_probe_bind_address: str = Field(
        default=":8081", min_length=1, description="Where /healthz and /readyz are served."
    )
    runner_gateway_target: str = Field(
        min_length=1,
        description="Where the controller quiesces a Sandbox's Runtime through the Environments proxy Service: "
        "one target, or a template such as `environments.{namespace}.svc:8082`.",
    )
    runner_gateway_token_file: Path | None = Field(
        default=None, description="Projected token path; absent when the controller presents its service SVID."
    )
    record_store: RecordStore = Field(
        description="Where the controller reads the templates Sandboxes name; the Deployment supplies the database URL."
    )

    @model_validator(mode="after")
    def caller_authentication(self) -> Self:
        if self.runner_gateway_tls is not None:
            self.runner_gateway_tls.validate_caller(self.runner_gateway_token_file, SANDBOX_CONTROLLER_URI)
        elif self.runner_gateway_token_file is None:
            raise ValueError("a bearer token file or service SVID is required")
        self.policy_service.tls.validate_caller(None, SANDBOX_CONTROLLER_URI)
        return self
