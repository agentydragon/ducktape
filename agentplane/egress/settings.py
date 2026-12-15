"""Authoring model for the Go egress proxy's deployment configuration.

cdk8s and black-box fixtures serialize these values; the Go process loads the
required YAML file and reads the database URL through its explicit Secret input.
"""

from __future__ import annotations

from ipaddress import IPv4Network, IPv6Network
from pathlib import Path
from typing import ClassVar

from pydantic import BaseModel, ConfigDict, Field, field_serializer, model_validator

from agentplane.identity.auth.listener import Listener
from agentplane.log_levels import LogLevels
from agentplane.net.peertls.config import EGRESS_PROXY_URI, PolicyServicePeer, ServiceSPIFFEID

# Go time.Duration stores nanoseconds in a signed 64-bit integer.
_MAX_TIMEOUT_SECONDS = (2**63 - 1) // 10**9


class APIServer(BaseModel):
    """An API server the proxy acts on by ServiceAccount impersonation."""

    model_config = ConfigDict(extra="forbid")

    host: str = Field(min_length=1, description="The host requests to this API server name.")
    port: int = Field(ge=1, le=65535, description="The port requests to this API server name.")
    token_file: Path = Field(
        description="File holding the proxy's own bearer for this API server, read on every request that "
        "substitutes it so a kubelet-rotated token is used from the next request on."
    )


class FeatureGates(BaseModel):
    model_config = ConfigDict(extra="forbid")

    git_smart_http: bool = False
    github_api: bool = False


class PostgresSettings(BaseModel):
    """Enable PostgreSQL egress with bounded sessions, cancellation workers and setup."""

    model_config = ConfigDict(extra="forbid")

    cancel_capacity: int = Field(strict=True, ge=1, le=100000)
    cancel_workers: int = Field(strict=True, ge=1, le=32)
    cancel_timeout_seconds: int = Field(strict=True, gt=0, le=_MAX_TIMEOUT_SECONDS)
    setup_timeout_seconds: int = Field(strict=True, gt=0, le=_MAX_TIMEOUT_SECONDS)
    drain_grace_seconds: int = Field(strict=True, gt=0, le=_MAX_TIMEOUT_SECONDS)

    @model_validator(mode="after")
    def check_capacity(self) -> PostgresSettings:
        if self.cancel_workers > self.cancel_capacity:
            raise ValueError("PostgreSQL cancel workers must not exceed cancellation capacity")
        return self


class Settings(BaseModel):
    """Static deployment settings rendered into a required YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_EGRESS_CONFIG_FILE"
    database_url_env: ClassVar[str] = "AGENTPLANE_EGRESS_DATABASE_URL"
    model_config = ConfigDict(extra="forbid")

    rules_namespace: str = Field(
        description="The one namespace holding the PolicySet, PolicyBinding and EgressCredential objects this "
        "proxy enforces. One deployment serves one set of egress policies; a caller's own namespace is unrelated to it."
    )
    credentials_namespace: str = Field(description="Namespace the rules' Secrets are read from.")
    allowed_service_account_namespaces: frozenset[str] = Field(
        description="Every namespace whose ServiceAccounts may authenticate here, the sandbox namespace included. "
        "An agent this cluster does not host runs where it runs, so naming its namespace is what lets it present a "
        "token at all; it grants nothing on its own, since a subject no binding names still reaches no rule."
    )

    @field_serializer("allowed_service_account_namespaces")
    def sort_allowed_service_account_namespaces(self, value: frozenset[str] | None) -> list[str] | None:
        return sorted(value) if value is not None else None

    _sort_admin_grpc_service_callers = field_serializer("admin_grpc_service_callers", return_type=list[str])(sorted)

    tls_passthrough_targets: list[str] = Field(
        default_factory=list,
        description="Exact service authorities carried as opaque TLS; each destination verifies its caller.",
    )
    feature_gates: FeatureGates | None = Field(default=None, exclude_if=lambda value: value is None)
    postgres: PostgresSettings | None = Field(default=None, exclude_if=lambda value: value is None)
    github_author_timeout_seconds: int | None = Field(
        default=None, strict=True, gt=0, le=_MAX_TIMEOUT_SECONDS, exclude_if=lambda value: value is None
    )
    github_stack_pr_lookup_parallelism: int | None = Field(
        default=None,
        strict=True,
        ge=1,
        le=16,
        exclude_if=lambda value: value is None,
        description="Maximum simultaneous PR detail reads per GitHub stack write.",
    )
    forward: Listener = Field(description="The one forward listener, transport and accepted hop credentials.")
    idle_timeout_seconds: int = Field(
        strict=True,
        gt=0,
        le=_MAX_TIMEOUT_SECONDS,
        description="Time a forward connection or intercepted tunnel may wait between requests. Set above the clients' "
        "idle connection pool limits to reduce races when a client reuses a connection.",
    )
    read_header_timeout_seconds: int = Field(
        strict=True,
        gt=0,
        le=_MAX_TIMEOUT_SECONDS,
        description="Time to read HTTP request headers on the forward listener or inside an intercepted tunnel, "
        "and to wait for the first byte after CONNECT.",
    )
    admin_listen_address: str = Field(
        default="0.0.0.0:8081",
        description="Shared gRPC listener address serving rules, health and, when configured, EgressAdmin.",
    )
    admin_grpc_service_callers: frozenset[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=frozenset,
        description=(
            "Exact service SPIFFE IDs admitted to EgressAdmin methods; empty disables that API. "
            "Requires the forward listener's TLS and SPIFFE client CA."
        ),
    )
    ca_cert: Path = Field(description="PEM certificate of the interception CA the runner containers trust.")
    ca_key: Path = Field(description="PEM private key of the interception CA.")
    upstream_ca_file: Path | None = Field(
        default=None,
        description="PEM bundle this proxy verifies destinations against. Needs the cluster's own CA on "
        "top of the public roots for a `clusterInternal` rule to reach the API server, whose serving "
        "certificate no public root signs. Unset falls back to the image's system roots, which reach "
        "public hosts only.",
    )
    kubeconfig: Path | None = Field(default=None, description="Kubeconfig to use; omit for in-cluster.")
    log_levels: LogLevels

    decision_history_size: int = Field(default=200, ge=1, le=1000)
    decision_retention_days: int = Field(default=7, ge=1, le=365)
    decision_queue_size: int = Field(default=2000, ge=1, le=100000)
    decision_batch_size: int = Field(default=100, ge=1, le=1000)
    local_api_server: APIServer | None = Field(
        default=None,
        description="The `local` API server kubernetesServiceAccount credentials act on. Unset, every such "
        "credential is unavailable. The proxy's RBAC, not this setting, bounds which accounts it may impersonate.",
    )
    exempt_networks: list[IPv4Network | IPv6Network] = Field(
        default_factory=list,
        description="Networks an admitted host may resolve into although they are not globally reachable.",
    )
    policy_service: PolicyServicePeer = Field(
        description="PolicyService, which every Identity read goes to: workload authentication and the rules watch."
    )

    @model_validator(mode="after")
    def validate_settings(self) -> Settings:
        if self.feature_gates and self.feature_gates.github_api and self.github_stack_pr_lookup_parallelism is None:
            raise ValueError("github_stack_pr_lookup_parallelism is required when enabling the GitHub API gate")
        if not self.allowed_service_account_namespaces:
            raise ValueError("allowed_service_account_namespaces must list at least one namespace")
        if self.admin_grpc_service_callers and not any(auth.mode == "spiffe" for auth in self.forward.auth):
            raise ValueError("admin_grpc_service_callers requires forward SPIFFE client trust")
        if self.forward.tls is None:
            raise ValueError("forward listener requires TLS")
        self.policy_service.tls.validate_caller(None, EGRESS_PROXY_URI)
        return self
