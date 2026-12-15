"""History Service deployment settings and configuration file name."""

from __future__ import annotations

import re
from typing import ClassVar, Self

from pydantic import BaseModel, ConfigDict, Field, field_serializer, field_validator, model_validator

from agentplane.eventblock.settings import EventBlockProfile
from agentplane.identity.auth.delegation import ServiceDelegation
from agentplane.identity.auth.listener import Listener
from agentplane.net.peertls.config import HISTORY_SERVICE_URI, PolicyServicePeer, ServiceSPIFFEID

MAX_DURATION_SECONDS = (2**63 - 1) // 1_000_000_000


def _valid_http_body_retention(value: str) -> bool:
    if value in {"none", "indefinite"}:
        return True
    match = re.fullmatch(r"([1-9][0-9]*)([smhd])", value)
    if match is None:
        return False
    amount = int(match.group(1))
    unit_ns = {"s": 1_000_000_000, "m": 60_000_000_000, "h": 3_600_000_000_000, "d": 86_400_000_000_000}
    return amount <= (2**63 - 1) // unit_ns[match.group(2)]


class IngressSettings(BaseModel):
    commit_entry_limit: int = Field(ge=1, le=4096)
    commit_byte_limit: int = Field(ge=1, le=4 << 20)
    frame_queue_limit: int = Field(ge=1, le=4096)
    event_block_writes: bool = Field(default=False, exclude_if=lambda v: not v)
    event_block_profile: EventBlockProfile | None = Field(default=None, exclude_if=lambda v: v is None)
    event_block_target_bytes_by_kind: dict[str, int] | None = Field(default=None, exclude_if=lambda v: v is None)

    model_config = ConfigDict(extra="forbid")
    writer_namespaces: frozenset[str] = Field(
        min_length=1,
        description="Namespaces in which live workload Identity credential records are resolved for journal writers.",
    )
    sampler_service_actor: ServiceSPIFFEID | None = Field(
        default=None,
        exclude_if=lambda value: not value,
        description="Exact Central Sampler service SVID admitted to push, and to delegate Session Identity provenance.",
    )
    allow_sampler_protection: bool = Field(
        default=False,
        exclude_if=lambda value: not value,
        description="Allow the configured Sampler to protect verified original journal prefixes in History.",
    )
    settle_deltas: bool = Field(
        default=True,
        description="Remove an item's streamed delta entries from stored history once its retained "
        "completion provably holds their concatenation. Turn off to keep every entry for debugging.",
    )
    http_body_retention: str | None = Field(
        default=None,
        exclude_if=lambda value: value is None,
        description="Retention for separate central Sampler HTTP bodies: none, indefinite, or a positive integer "
        "duration in seconds, minutes, hours or days. "
        "The current policy covers all surviving detached bodies from capture time. Omission keeps existing "
        "deadlines and retains new digest-bearing bodies indefinitely.",
    )
    http_body_gc_batch_size: int | None = Field(
        default=None,
        ge=1,
        le=1000,
        exclude_if=lambda value: value is None,
        description="Maximum expired HTTP bodies deleted per transaction. Defaults to fold_page_size.",
    )
    http_body_gc_interval_s: float | None = Field(
        default=None,
        ge=0.001,
        le=86400,
        allow_inf_nan=False,
        exclude_if=lambda value: value is None,
        description="Seconds between expired-body scans when caught up. Defaults to fold_interval_s.",
    )

    _sorted_writer_namespaces = field_serializer("writer_namespaces", return_type=list[str])(sorted)

    @model_validator(mode="after")
    def protection_requires_sampler(self) -> Self:
        if self.allow_sampler_protection and self.sampler_service_actor is None:
            raise ValueError("allow_sampler_protection requires sampler_service_actor")
        return self

    @field_validator("http_body_retention")
    @classmethod
    def validate_http_body_retention(cls, value: str | None) -> str | None:
        if value is not None and not _valid_http_body_retention(value):
            raise ValueError("must be none, indefinite, or a positive integer duration such as 24h or 7d")
        return value


class Settings(BaseModel):
    """Complete non-secret runtime settings, authored in the mounted YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE"
    model_config = ConfigDict(extra="forbid")

    reader_service_callers: frozenset[ServiceSPIFFEID] = Field(
        default=frozenset(),
        exclude_if=lambda value: not value,
        description="Exact component SVIDs granted backend-wide History read access.",
    )
    service_delegation: ServiceDelegation | None = Field(
        default=None,
        exclude_if=lambda value: not value,
        description="Independent exact service actors allowed to read History as a live effective Identity.",
    )
    request_timeout_s: float = Field(default=15, gt=0, le=60)
    migration_timeout_s: float = Field(default=600, ge=0.001, le=86400)
    rpc: Listener
    policy_namespace: str = Field(
        default="", description="Namespace of Session grants. Empty restricts Identity reads to own Sessions."
    )
    policy_service: PolicyServicePeer = Field(description="PolicyService serving every Identity this service resolves.")
    ingress: IngressSettings
    fold_concurrency: int = Field(default=4, ge=1, le=64)
    # A backfill advances each Session one page per cycle; the history store serves at most 1000.
    fold_page_size: int = Field(default=1000, ge=1, le=1000)
    fold_interval_s: float = Field(default=2, ge=1e-9, le=MAX_DURATION_SECONDS, allow_inf_nan=False)
    native_frame_read_batch_size: int = Field(
        default=200, ge=1, description="Maximum linked sequences per raw-history query, independent of API pagination."
    )
    watch_lease_s: float = Field(
        default=300, gt=0, description="Seconds a WatchSessionSummaries stream lasts before planned renewal."
    )

    _sorted_reader_service_callers = field_serializer("reader_service_callers", return_type=list[ServiceSPIFFEID])(
        sorted
    )

    @model_validator(mode="after")
    def policy_service_as_history(self) -> Self:
        self.policy_service.tls.validate_caller(None, HISTORY_SERVICE_URI)
        return self
