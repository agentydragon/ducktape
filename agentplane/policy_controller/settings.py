"""Authoring schema for the Go Policy Controller's deployment settings."""

from __future__ import annotations

from collections.abc import Mapping, Set
from enum import StrEnum
from typing import ClassVar, Self

from pydantic import BaseModel, ConfigDict, Field, field_serializer, model_validator

from agentplane.net.peertls.config import ServerTLSListener, ServiceSPIFFEID


class IdentityStore(StrEnum):
    KUBERNETES = "kubernetes"
    DATABASE = "database"


class ClaimOwnerKind(StrEnum):
    SANDBOX = "sandbox"
    SESSION = "session"
    CONNECTION = "connection"


class Settings(BaseModel):
    """Complete non-secret settings authored in the required YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE"
    # Runtime Secret input: the URL of the Policy Controller's own PostgreSQL database.
    database_url_env: ClassVar[str] = "AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL"
    model_config = ConfigDict(extra="forbid")

    policy_namespace: str = Field(min_length=1, description="Namespace where the PolicySets and PolicyBindings live.")
    subject_namespaces: Set[str] = Field(
        min_length=1, description="Namespaces whose ServiceAccounts a PolicyBinding may bind."
    )
    accounts_namespace: str = Field(
        min_length=1,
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
    declaration_services: Set[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=frozenset,
        description=(
            "Exact service SPIFFE IDs of the Identity provider, allowed only DeclareIdentity and "
            "WithdrawDeclaredIdentity; none may also be a reader, writer or claim owner; requires grpc_tls.client_ca_file."
        ),
    )
    claim_owners: Mapping[ServiceSPIFFEID, ClaimOwnerKind] = Field(
        exclude_if=lambda value: not value,
        default_factory=dict,
        description=(
            "Exact service SPIFFE IDs allowed the Identity claim methods, each with the kind of claim it owns; "
            "a claim's owner kind is derived from the caller's entry, never from a request; requires grpc_tls.client_ca_file."
        ),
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

    identity_store: IdentityStore = Field(
        description=(
            "Where the Identity record lives. The Policy Controller refuses to start with `database` until "
            "database-backed records exist."
        )
    )
    database_max_connections: int = Field(
        ge=1, le=100, description="Upper bound of the Policy Controller's database connection pool."
    )
    binding_sweep_interval_seconds: int = Field(
        ge=1,
        le=3600,
        description=(
            "How often the replica holding the database sweep lease deletes PolicyBindings that name no live "
            "Identity. The lease outlives a missed sweep by three intervals."
        ),
    )

    @field_serializer(
        "subject_namespaces", "reader_services", "writer_services", "declaration_services", "workload_namespaces"
    )
    def sorted_names(self, names: Set[str]) -> list[str]:
        return sorted(names)

    @model_validator(mode="after")
    def service_client_trust(self) -> Self:
        if (
            self.reader_services or self.writer_services or self.declaration_services or self.claim_owners
        ) and self.grpc_tls.client_ca_file is None:
            raise ValueError("PolicyService service allowlists require grpc_tls.client_ca_file")
        return self

    @model_validator(mode="after")
    def _declaration_services_hold_no_other_role(self) -> Self:
        others = self.reader_services | self.writer_services | set(self.claim_owners)
        if overlap := self.declaration_services & others:
            raise ValueError(f"declaration services hold no other PolicyService role: {sorted(overlap)}")
        return self

    @model_validator(mode="after")
    def _workload_issuance_is_set_together(self) -> Self:
        if (self.workload_issuer is None) != (not self.workload_namespaces):
            raise ValueError("workload_issuer and workload_namespaces are set together")
        return self
