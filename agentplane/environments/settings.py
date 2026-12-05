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


class EnvironmentService(BaseModel):
    """Every-replica RPC settings, enabled only after the accepting image is pinned."""

    model_config = ConfigDict(extra="forbid")
    rpc: Listener
    policy_namespace: str = Field(min_length=1)
    service_readers: tuple[ServiceSPIFFEID, ...] = ()
    service_managers: tuple[ServiceSPIFFEID, ...] = ()
    service_launchers: tuple[ServiceSPIFFEID, ...] = ()
    service_operators: tuple[ServiceSPIFFEID, ...] = ()
    # Service requesters automatic wake accepts, in WakeEnvironment and in read-only eligibility.
    wake_service_callers: tuple[ServiceSPIFFEID, ...] = ()
    wake_executors: tuple[ServiceSPIFFEID, ...] = Field(
        default=(),
        exclude_if=lambda value: not value,
        description="Exact service SVIDs that may call WakeEnvironment after reserving their own wake budget.",
    )
    service_delegation: ServiceDelegation | None = None
    runtime_proxy: RuntimeProxy | None = Field(default=None, exclude_if=lambda value: value is None)
    runtime_catalog: Catalog | None = None
    template_writers: tuple[ServiceSPIFFEID, ...] = Field(
        default=(),
        exclude_if=lambda value: not value,
        description="Exact service SVIDs that may read and write templates through the template RPCs; "
        "they need record_store.",
    )

    @model_validator(mode="after")
    def authentication(self) -> Self:
        if not any(method.mode == "spiffe" for method in self.rpc.auth):
            raise ValueError("EnvironmentService rpc.auth must include spiffe")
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
    """The Environments database: a copy of every Sandbox record while the custom resources stay the authority, or
    the records themselves."""

    model_config = ConfigDict(extra="forbid")
    database_max_connections: int = Field(ge=1, le=100, description="Bounds the database pool.")
    sweep_interval_s: int | None = Field(
        default=None,
        gt=0,
        exclude_if=lambda value: value is None,
        description="Period of the mirror's sweep, which drops rows of Sandboxes deleted while no replica led; "
        "authoritative rows have no mirror and take none.",
    )
    serve_reads: bool = Field(
        default=False,
        exclude_if=lambda value: not value,
        description="Answer EnvironmentService Get, List and Watch from the rows instead of the API server.",
    )
    authoritative: bool = Field(
        default=False,
        exclude_if=lambda value: not value,
        description="Make the rows the Sandbox records, which the controller, EnvironmentService and resume read and "
        "write; nothing reads or copies the custom resources.",
    )

    @model_validator(mode="after")
    def authoritative_rows(self) -> Self:
        if self.authoritative and not self.serve_reads:
            raise ValueError("record_store.authoritative needs serve_reads")
        if self.authoritative != (self.sweep_interval_s is None):
            raise ValueError("record_store.sweep_interval_s is required exactly when the mirror runs")
        return self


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

    policy_service_workload_writer: bool = Field(
        default=False,
        exclude_if=lambda value: not value,
        description="Manage Sandbox registrations through PolicyService using the Sandbox Controller SVID.",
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
    record_store: RecordStore | None = Field(
        default=None,
        exclude_if=lambda value: value is None,
        description="Enabled only after the accepting image is pinned; the Deployment then supplies the database URL.",
    )

    @model_validator(mode="after")
    def caller_authentication(self) -> Self:
        if self.runner_gateway_tls is not None:
            self.runner_gateway_tls.validate_caller(self.runner_gateway_token_file, SANDBOX_CONTROLLER_URI)
        elif self.runner_gateway_token_file is None:
            raise ValueError("a bearer token file or service SVID is required")
        self.policy_service.tls.validate_caller(None, SANDBOX_CONTROLLER_URI)
        if self.record_store is not None and self.record_store.serve_reads and self.environment_service is None:
            raise ValueError("record_store.serve_reads needs environment_service")
        if (
            self.record_store is None
            and self.environment_service is not None
            and self.environment_service.template_writers
        ):
            raise ValueError("environment_service.template_writers needs record_store")
        return self
