"""Authoring schema for the Go Policy Controller's deployment settings."""

from __future__ import annotations

from collections.abc import Mapping, Set
from enum import StrEnum
from typing import ClassVar, Self

from pydantic import BaseModel, ConfigDict, Field, field_serializer, model_validator

from agentplane.net.peertls.config import (
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    ClientTLS,
    ServerTLSListener,
    ServiceSPIFFEID,
)


class ClaimOwnerKind(StrEnum):
    SANDBOX = "sandbox"
    SESSION = "session"
    CONNECTION = "connection"


class WorkloadRegistrationStore(StrEnum):
    """Where workload registrations live. CLEANUP(added 2026-12-05): remove with the native WorkloadCredential path
    once staging runs DATABASE."""

    KUBERNETES = "kubernetes"
    # The first start abandons the native records: their workloads request new registrations.
    DATABASE = "database"


class WorkloadWriterNamespaces(BaseModel):
    model_config = ConfigDict(extra="forbid")

    sandbox_controller: Set[str] = Field(
        min_length=1, description="Namespaces the Sandbox Controller may manage workload registrations in."
    )
    actions: Set[str] = Field(
        default_factory=frozenset,
        exclude_if=lambda value: not value,
        description="Namespaces in which Actions may manage Action-box registrations.",
    )
    standing: Set[str] = Field(
        default_factory=frozenset,
        exclude_if=lambda value: not value,
        description="Namespaces in which the Crossplane provider may manage standing registrations.",
    )

    @field_serializer("sandbox_controller", "actions", "standing")
    def sorted_names(self, names: Set[str]) -> list[str]:
        return sorted(names)


class EnvironmentServicePeer(BaseModel):
    """EnvironmentService over mutual TLS with the Policy Controller's SVID; mirrors the Go `environmentService`."""

    model_config = ConfigDict(extra="forbid")

    target: str = Field(min_length=1, description="Environments gRPC host:port for EnvironmentService.")
    request_timeout_s: float = Field(gt=0, allow_inf_nan=False)
    tls: ClientTLS = Field(description="Verify the Environments SVID and present the Policy Controller SVID.")

    @model_validator(mode="after")
    def validate_caller(self) -> Self:
        if self.tls.server_uri != SANDBOX_CONTROLLER_URI:
            raise ValueError(f"environment_service.tls.server_uri must be {SANDBOX_CONTROLLER_URI!r}")
        self.tls.validate_caller(None, POLICY_CONTROLLER_URI)
        return self


class Settings(BaseModel):
    """Complete non-secret settings authored in the required YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE"
    # Runtime Secret input: the URL of the Policy Controller's own PostgreSQL database.
    database_url_env: ClassVar[str] = "AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL"
    model_config = ConfigDict(extra="forbid")

    kubernetes_enabled: bool = Field(
        default=True, exclude_if=lambda value: value, description="Run Kubernetes reconciliation and live target reads."
    )
    policy_namespace: str = Field(min_length=1, description="Policy catalog namespace returned by the API.")
    subject_namespaces: Set[str] = Field(
        default_factory=frozenset,
        exclude_if=lambda value: not value,
        description="Namespaces whose ServiceAccounts a PolicyBinding may bind.",
    )
    accounts_namespace: str | None = Field(
        default=None,
        min_length=1,
        exclude_if=lambda value: value is None,
        description=(
            "Namespace where ManagedServiceAccounts' ServiceAccounts are created; ServiceAccountGrants may name "
            "accounts here as well as in subject_namespaces."
        ),
    )
    metrics_bind_address: str = Field(default=":8080", min_length=1, description="Where Prometheus metrics are served.")
    health_probe_bind_address: str = Field(
        default=":8081",
        min_length=1,
        description='Where /healthz and /readyz are served: a TCP address, or "fd:N" for an inherited listener.',
    )
    grpc_tls: ServerTLSListener = Field(description="Server-authenticated TLS listener for PolicyService.")
    reader_services: Set[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=frozenset,
        description="Exact service SPIFFE IDs allowed to read all policy resources; requires grpc_tls.client_ca_file.",
    )
    writer_services: Set[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=frozenset,
        description="Exact service SPIFFE IDs allowed to create and revoke operator policy resources; requires grpc_tls.client_ca_file.",
    )
    policy_manager_services: Set[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=frozenset,
        description="Exact service SPIFFE IDs allowed to create, update and delete policy sets and bindings.",
    )
    claim_owners: Mapping[ServiceSPIFFEID, ClaimOwnerKind] = Field(
        exclude_if=lambda value: not value,
        default_factory=dict,
        description=(
            "Exact service SPIFFE IDs allowed the Identity claim methods, each with the kind of claim it owns; "
            "a claim's owner kind is derived from the caller's entry, never from a request; requires grpc_tls.client_ca_file."
        ),
    )
    workload_reader_namespaces: Mapping[ServiceSPIFFEID, Set[str]] = Field(
        exclude_if=lambda value: not value,
        default_factory=dict,
        description="Issuer namespaces in which each exact service SPIFFE ID may resolve workload credentials.",
    )
    workload_writer_namespaces: WorkloadWriterNamespaces | None = Field(
        default=None, exclude_if=lambda value: value is None
    )
    workload_issuer: str | None = Field(
        default=None,
        min_length=1,
        description="cert-manager ClusterIssuer that signs WorkloadCredentials' certificates; set with workload_namespaces.",
    )
    workload_namespaces: Set[str] = Field(
        default_factory=frozenset,
        description="Namespaces whose WorkloadCredentials this controller issues; empty issues none.",
    )
    workload_registrations: WorkloadRegistrationStore = Field(
        default=WorkloadRegistrationStore.KUBERNETES,
        exclude_if=lambda value: value is WorkloadRegistrationStore.KUBERNETES,
        description="Where workload registrations live; DATABASE requires workload_issuer.",
    )

    environment_service: EnvironmentServicePeer | None = Field(
        default=None,
        exclude_if=lambda value: value is None,
        description=(
            "EnvironmentService, which answers the Sandbox checks of launcher grants, Sandbox grants and registrations, "
            "and Kubernetes mode's owner checks; required in Kubernetes mode. Without it the Sandbox checks fail."
        ),
    )

    database_max_connections: int = Field(
        ge=1, le=100, description="Upper bound of the Policy Controller's database connection pool."
    )
    binding_sweep_interval_seconds: int = Field(
        ge=1, le=3600, description="How often to sweep policies for expiry and, in Kubernetes mode, check their owners."
    )

    @field_serializer(
        "subject_namespaces", "reader_services", "writer_services", "policy_manager_services", "workload_namespaces"
    )
    def sorted_names(self, names: Set[str]) -> list[str]:
        return sorted(names)

    @field_serializer("workload_reader_namespaces")
    def sorted_workload_reader_namespaces(self, scopes: Mapping[str, Set[str]]) -> dict[str, list[str]]:
        return {caller: sorted(scopes[caller]) for caller in sorted(scopes)}

    @model_validator(mode="after")
    def service_client_trust(self) -> Self:
        if (
            self.reader_services
            or self.writer_services
            or self.policy_manager_services
            or self.claim_owners
            or self.workload_reader_namespaces
            or self.workload_writer_namespaces
        ) and self.grpc_tls.client_ca_file is None:
            raise ValueError("PolicyService service allowlists require grpc_tls.client_ca_file")
        return self

    @model_validator(mode="after")
    def kubernetes_settings(self) -> Self:
        if self.kubernetes_enabled:
            if not self.subject_namespaces or self.accounts_namespace is None:
                raise ValueError("Kubernetes mode requires subject_namespaces and accounts_namespace")
            if self.environment_service is None:
                raise ValueError("Kubernetes mode requires environment_service")
        elif self.subject_namespaces or self.accounts_namespace or self.workload_issuer or self.workload_namespaces:
            raise ValueError("Kubernetes settings require kubernetes_enabled")
        if (self.workload_issuer is None) != (not self.workload_namespaces):
            raise ValueError("workload_issuer and workload_namespaces are set together")
        if self.workload_registrations is WorkloadRegistrationStore.DATABASE and self.workload_issuer is None:
            raise ValueError("database workload_registrations requires workload_issuer")
        for namespaces in self.workload_reader_namespaces.values():
            if not namespaces or not namespaces <= self.workload_namespaces:
                raise ValueError("each workload reader scope requires at least one issuer namespace")
        writers = self.workload_writer_namespaces
        if (
            writers
            and not (writers.sandbox_controller | writers.actions | writers.standing) <= self.workload_namespaces
        ):
            raise ValueError("workload writer scopes require issuer namespaces")
        return self
