"""Authoring schema for the Go Sessions (Session Dispatcher) deployment settings.

The black-box tests serialize this model into the Go binary's strict settings loader.
"""

from __future__ import annotations

from collections.abc import Set
from enum import StrEnum
from pathlib import Path
from typing import ClassVar

from pydantic import BaseModel, ConfigDict, Field, field_serializer, field_validator, model_validator

from agentplane.identity.auth.delegation import ServiceDelegation
from agentplane.identity.auth.listener import Listener
from agentplane.net.peertls.config import (
    CENTRAL_SAMPLER_URI,
    GATEWAY_SESSIONS_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    ClientTLS,
    PolicyServicePeer,
    ServiceSPIFFEID,
)


class IdentityClaims(StrEnum):
    ENABLED = "enabled"
    DISABLED = "disabled"


class CentralSamplerTarget(BaseModel):
    model_config = ConfigDict(extra="forbid")
    target: str = Field(min_length=1)
    token_file: Path | None = Field(
        default=None, description="Projected bearer token; omit when TLS uses the Sessions role service SVID."
    )
    tls: ClientTLS | None = Field(
        default=None,
        description="Verify the Central Sampler server SVID and optionally authenticate with a service SVID.",
    )

    @model_validator(mode="after")
    def validate_caller_authentication(self) -> CentralSamplerTarget:
        if self.tls is not None and self.tls.server_uri != CENTRAL_SAMPLER_URI:
            raise ValueError("central_sampler.tls.server_uri must identify the Central Sampler")
        if self.tls is not None:
            self.tls.validate_caller(self.token_file, GATEWAY_SESSIONS_URI)
        elif self.token_file is None:
            raise ValueError("a bearer token file or service SVID is required")
        return self


class Settings(BaseModel):
    """Complete non-secret static settings authored in the mounted YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_SESSIONS_CONFIG_FILE"
    dispatcher_database_url_env: ClassVar[str] = "AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL"
    model_config = ConfigDict(extra="forbid")

    sandbox_namespace: str = Field(min_length=1, description="Namespace of Agentplane Sandboxes.")
    policy_namespace: str = Field(
        min_length=1, description="Namespace holding the Identities a workload SVID may name."
    )
    identity_claims: IdentityClaims = Field(
        description="ENABLED: claim the Identity of every open Session at PolicyService. DISABLED: make no claim call."
    )
    identity_claim_sync_interval_seconds: int | None = Field(
        default=None, ge=1, description="Period of the claim sync; required exactly when claims are enabled."
    )
    identity_claim_timeout_seconds: int | None = Field(
        default=None,
        ge=1,
        description="Bound on each claim release, compensation and sync run; required exactly when claims are "
        "enabled and at most the sync interval.",
    )
    policy_service: PolicyServicePeer = Field(
        description="PolicyService serving Identity reads and workload authentication."
    )
    runner_token_file: Path | None = Field(
        default=None, description="Projected caller token; omit when gateway_tls uses the Sessions role SVID."
    )
    # CLEANUP(added 2026-12-04): The Sessions binary reads neither kubernetes_client_qps nor wake_service_callers
    #   since automatic wake moved to EnvironmentService's WakeEnvironment; they render only for the previous image.
    #   Remove both, here and in internal/app/config.go, once a Sessions image from that change is pinned.
    kubernetes_client_qps: float = Field(
        default=0.0,
        allow_inf_nan=False,
        description="Kubernetes client requests per second; zero uses client-go's default, -1 disables its limiter.",
    )

    rpc: Listener = Field(description="The shared TLS gRPC listener and its explicitly enabled auth modes.")
    gateway_tls: ClientTLS = Field(
        description="Verify the Environments SVID and authenticate with the Sessions role SVID."
    )
    runner_control_target_template: str = Field(
        default="environments.{namespace}.svc:8082",
        min_length=1,
        description="Stable Environments Service target or template used for each Sandbox Runtime proxy.",
    )
    environment_service_target: str | None = Field(
        default=None,
        min_length=1,
        exclude_if=lambda value: value is None,
        description="EnvironmentService target or {namespace} template, dialed with gateway_tls; omitted, the "
        "Environments Service in sandbox_namespace.",
    )
    dispatcher_service_delegation: ServiceDelegation | None = Field(default=None, exclude_if=lambda value: not value)
    dispatcher_service_callers: Set[ServiceSPIFFEID] = Field(
        default_factory=frozenset,
        exclude_if=lambda value: not value,
        description="Exact service SVIDs granted Dispatcher component authority.",
    )
    wake_service_callers: Set[ServiceSPIFFEID] = Field(
        default_factory=frozenset,
        exclude_if=lambda value: not value,
        description="Exact Dispatcher service SVIDs allowed to request automatic Sandbox wake, subject to wakeOnSend.",
    )
    max_queued_per_session: int = Field(default=1000, ge=1, description="Queued commands per Session.")
    dispatcher_watch_lease_seconds: int = Field(default=300, ge=1, description="Dispatcher watch stream lease.")
    mailbox_message_body_limit_bytes: int = Field(
        default=32 * 1024, ge=1, description="Most UTF-8 bytes in one direct message body."
    )
    mailbox_notice_quiet_seconds: float = Field(
        default=2.0,
        ge=0,
        le=3600,
        allow_inf_nan=False,
        description="Wait after the newest unannounced mailbox entry before a notice is prepared.",
    )
    mailbox_notice_max_wait_seconds: float = Field(
        default=10.0,
        gt=0,
        le=3600,
        allow_inf_nan=False,
        description="Most a mailbox's oldest unannounced entry waits for a notice, however busy it is.",
    )
    unacknowledged_mailbox_messages_per_sender: int = Field(
        default=128, ge=1, description="Unacknowledged direct messages one sender Identity may hold in a mailbox."
    )
    runner_request_timeout_seconds: int = Field(default=10, ge=1, description="Per-Sandbox Runner call timeout.")

    central_sampler: CentralSamplerTarget | None = Field(
        default=None, description="Central sampler target; omission disables central session admission."
    )

    @model_validator(mode="after")
    def validate_service_caller_scopes(self) -> Settings:
        # The Dispatcher's own SVID attributes its in-process mailbox notices; it is never an RPC caller.
        if not self.wake_service_callers - {GATEWAY_SESSIONS_URI} <= self.dispatcher_service_callers:
            raise ValueError("wake_service_callers must be a subset of dispatcher_service_callers")
        if self.dispatcher_service_delegation is not None:
            dispatcher_methods = {
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ChangeModel",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ChangeReasoningEffort",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/InterruptTurn",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/CreateSession",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/GetSession",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ListSessions",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/WatchSessions",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/GetDispatch",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/WatchDispatches",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ListDispatches",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/ListSessionDispatches",
                "/agentplane.runner_gateway.dispatcher.SessionDispatcher/CancelDispatch",
            }
            if not set(self.dispatcher_service_delegation.methods) <= dispatcher_methods:
                raise ValueError("dispatcher_service_delegation methods must belong to SessionDispatcher")
        return self

    @model_validator(mode="after")
    def validate_identity_claims(self) -> Settings:
        timing = (self.identity_claim_sync_interval_seconds, self.identity_claim_timeout_seconds)
        if self.identity_claims is IdentityClaims.DISABLED:
            if any(value is not None for value in timing):
                raise ValueError("identity_claim_* timings require identity_claims enabled")
        elif None in timing:
            raise ValueError("identity_claims enabled requires the sync interval and timeout")
        elif self.identity_claim_timeout_seconds > self.identity_claim_sync_interval_seconds:  # type: ignore[operator]
            raise ValueError("identity_claim_timeout_seconds must not exceed identity_claim_sync_interval_seconds")
        return self

    @model_validator(mode="after")
    def validate_receiver_and_control_tls(self) -> Settings:
        if self.gateway_tls.server_uri not in {SESSION_DISPATCHER_URI, SANDBOX_CONTROLLER_URI}:
            raise ValueError("gateway_tls.server_uri must identify the Gateway or Environments Runtime proxy")
        self.gateway_tls.validate_caller(self.runner_token_file, GATEWAY_SESSIONS_URI)
        self.policy_service.tls.validate_caller(None, GATEWAY_SESSIONS_URI)
        return self

    @field_validator("kubernetes_client_qps")
    @classmethod
    def validate_kubernetes_client_qps(cls, value: float) -> float:
        if value < 0 and value != -1:
            raise ValueError("kubernetes_client_qps must be -1 or nonnegative")
        return value

    @field_serializer("wake_service_callers", "dispatcher_service_callers")
    def sorted_service_callers(self, value: Set[str]) -> list[str]:
        return sorted(value)
