"""YAML deployment configuration; GitHub secrets are supplied through Secret-backed environment variables."""

from datetime import date
from pathlib import Path
from typing import Annotated, ClassVar, Literal, Self

from pydantic import AnyHttpUrl, BaseModel, ConfigDict, Field, model_validator

from agentplane.identity.auth.listener import Listener, SPIFFEAuth
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    NOTIFICATIONS_URI,
    SESSION_DISPATCHER_URI,
    ClientTLS,
    PolicyServicePeer,
    ServiceSPIFFEID,
)
from util.urls import HttpEndpointUrl

PositiveSeconds = Annotated[float, Field(gt=0, allow_inf_nan=False)]


def validate_outbound_caller(
    tls: ClientTLS | None, token_file: Path | None, expected_server_uris: tuple[str, ...]
) -> None:
    if tls is None:
        if token_file is None:
            raise ValueError("token_file is required when caller SVID TLS is not configured")
        return
    tls.validate_caller(token_file, NOTIFICATIONS_URI)
    if tls.server_uri not in expected_server_uris:
        raise ValueError(f"tls.server_uri must be one of {expected_server_uris!r}")


class ActionsSettings(BaseModel):
    tls: ClientTLS | None = None
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True)
    url: HttpEndpointUrl = Field(description="Base URL of the Actions Service's canonical request/event read API.")
    token_file: Path | None = Field(
        default=None,
        description="Path to the rotating projected token for Actions when caller SVID TLS is not configured.",
    )
    request_timeout_s: PositiveSeconds = 5

    @model_validator(mode="after")
    def caller_authentication(self) -> Self:
        validate_outbound_caller(self.tls, self.token_file, (ACTIONS_URI,))
        return self


class GitHubRetentionSettings(BaseModel):
    """Maintenance settings also usable without a configured GitHub App."""

    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True)
    fact_retention_hours: int | None = Field(
        default=168,
        exclude_if=lambda value: value == 168,
        ge=1,
        le=87600,
        description=(
            "Hours to retain GitHub delivery facts (including IDs, digests and subject links) and generated "
            "mergeability transitions; null retains both indefinitely. This bounds replay and deduplication. "
            "Raw webhook bodies and inbox payloads have separate lifetimes."
        ),
    )
    raw_body_retention_hours: int | None = Field(
        default=72,
        exclude_if=lambda value: value == 72,
        ge=0,
        le=87600,
        description=(
            "Hours to retain raw GitHub webhook bodies; zero stores no new body and expires existing bodies on the next "
            "maintenance pass, while null retains bodies indefinitely. Finite retention cannot exceed fact retention."
        ),
    )

    @model_validator(mode="after")
    def retention_windows(self) -> Self:
        facts_hours = self.fact_retention_hours
        payload_hours = self.raw_body_retention_hours
        if payload_hours is None and facts_hours is not None:
            raise ValueError("infinite GitHub payload retention requires infinite fact_retention_hours")
        if payload_hours is not None and facts_hours is not None and payload_hours > facts_hours:
            raise ValueError("raw_body_retention_hours cannot exceed fact_retention_hours")
        return self


class GitHubSettings(GitHubRetentionSettings):
    async_receipts: bool
    wake_mode: Literal["app", "shadow", "targeted"]
    api_url: HttpEndpointUrl = Field(
        default=AnyHttpUrl("https://api.github.com"),
        description="Trusted GitHub REST API base URL; receives App JWTs and installation tokens. Supports a path prefix.",
    )
    request_timeout_s: PositiveSeconds = 5
    api_version: date = Field(default=date(2022, 11, 28), description="GitHub REST API version header date.")

    app_id: int = Field(gt=0, description="Public numeric GitHub App ID; not a secret.")
    freshness_seconds: int = Field(
        default=600,
        ge=60,
        le=3600,
        description="Maximum age of shared GitHub access validation and subject repair, in seconds.",
    )
    pr_repair_interval_seconds: int = Field(
        ge=60, le=86400, description="Base interval between periodic PR repairs, before adding up to 20% jitter."
    )
    pr_api_requests_per_hour: int = Field(
        ge=1, le=5000, description="Sustained HTTP requests per hour per installation for PR reconciliation."
    )
    pr_api_request_burst: int = Field(
        ge=1, le=100, description="Requests worth of credit per installation when admitting PR refreshes."
    )
    max_body_bytes: int = Field(
        default=1024 * 1024, ge=1024, le=25 * 1024 * 1024, description="Maximum raw webhook request body size in bytes."
    )
    webhook_concurrency: int = Field(ge=1, le=64, description="Concurrent webhook bodies through durable commit.")
    webhook_queue_size: int = Field(ge=0, le=1024, description="Requests waiting before body buffering per replica.")
    webhook_queue_wait_ms: int = Field(ge=1, le=10000)
    webhook_timeout_ms: int = Field(ge=1, le=60000, description="Includes admission, body read and commit.")

    @model_validator(mode="after")
    def webhook_deadlines(self) -> GitHubSettings:
        if self.webhook_queue_wait_ms >= self.webhook_timeout_ms:
            raise ValueError("webhook_queue_wait_ms must leave time for ingestion")
        return self

    @model_validator(mode="after")
    def repair_interval(self) -> Self:
        if self.pr_repair_interval_seconds < self.freshness_seconds:
            raise ValueError("pr_repair_interval_seconds must be at least freshness_seconds")
        return self


class SessionDispatcherSettings(BaseModel):
    tls: ClientTLS | None = None
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True)
    target: str = Field(description="Session Dispatcher gRPC host:port for queued runner notices.")
    request_timeout_s: PositiveSeconds = 15
    token_file: Path | None = Field(
        default=None,
        description="Path to the rotating projected token for the Session Dispatcher when caller SVID TLS is not configured.",
    )

    @model_validator(mode="after")
    def caller_authentication(self) -> Self:
        validate_outbound_caller(self.tls, self.token_file, (SESSION_DISPATCHER_URI,))
        return self


class QuotaSettings(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True)

    sessions_per_account: int = Field(
        default=64, ge=1, description="Maximum Sessions with subscriptions per owning Identity."
    )
    active_subscriptions_per_session: int = Field(
        default=64, ge=1, description="Maximum non-cancelled, unexpired subscriptions per Session."
    )


class Settings(BaseModel):
    config_file_env: ClassVar[str] = "AGENTPLANE_NOTIFICATIONS_CONFIG_FILE"
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True)
    namespace: str = Field(description="Workload credential, Identity and destination Sandbox namespace.")
    discover_dispatcher_watches: bool = Field(default=False, exclude_if=lambda value: not value)
    dispatcher_subscriptions: bool = Field(default=False, exclude_if=lambda value: not value)
    source_workers: int = Field(ge=1, le=256)
    database_max_open: int = Field(ge=1, le=1024)
    database_max_idle: int = Field(ge=0, le=1024)
    actions: ActionsSettings
    session_dispatcher: SessionDispatcherSettings
    operator_reader_services: list[ServiceSPIFFEID] = Field(
        default_factory=list,
        exclude_if=lambda value: not value,
        description="Exact service SVIDs admitted to read-only Session diagnostics; they do not assert an agent Identity.",
    )
    quotas: QuotaSettings = Field(default_factory=QuotaSettings)
    request_timeout_s: PositiveSeconds = Field(
        default=15, description="Bounds a call's backend work and each write to a watch stream."
    )
    host: str = "0.0.0.0"
    rpc: Listener
    http_port: int = Field(
        default=8081, ge=1, le=65535, description="The HTTP listener's port, used only for the signed GitHub webhook."
    )

    policy_service: PolicyServicePeer = Field(
        description="PolicyService, where every Identity reader learns the live Identities."
    )

    @model_validator(mode="after")
    def service_operator_readers(self) -> Settings:
        if self.database_max_idle > self.database_max_open:
            raise ValueError("database_max_idle cannot exceed database_max_open")
        if len(set(self.operator_reader_services)) != len(self.operator_reader_services):
            raise ValueError("operator_reader_services must not contain duplicates")
        if not any(isinstance(method, SPIFFEAuth) for method in self.rpc.auth):
            raise ValueError("rpc requires SPIFFE client trust")
        if self.policy_service is not None:
            self.policy_service.tls.validate_caller(None, NOTIFICATIONS_URI)
        return self

    github: GitHubSettings | GitHubRetentionSettings | None = Field(
        default=None, description="GitHub App and retention settings. Retention alone does not enable the source."
    )
