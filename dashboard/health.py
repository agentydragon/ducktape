"""Wire contract for independent Dashboard source health events."""

from __future__ import annotations

from datetime import UTC, datetime
from enum import StrEnum
from typing import Literal

from pydantic import BaseModel, ConfigDict, field_serializer, field_validator


class HealthStatus(StrEnum):
    HEALTHY = "healthy"
    DEGRADED = "degraded"
    UNAVAILABLE = "unavailable"


class Freshness(StrEnum):
    CURRENT = "current"
    STALE = "stale"
    UNKNOWN = "unknown"


class SourceHealth(BaseModel):
    """Source state carried on an SSE stream, separate from view payloads."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    source: Literal["quota", "spend"]
    status: HealthStatus
    detail: str
    observed_at: datetime | None
    freshness: Freshness
    waiting: bool = False

    @field_validator("observed_at")
    @classmethod
    def normalize_observed_at(cls, value: datetime | None) -> datetime | None:
        if value is None:
            return None
        if value.tzinfo is None:
            raise ValueError("observed_at must include a timezone")
        return value.astimezone(UTC)

    @field_serializer("observed_at")
    def serialize_observed_at(self, value: datetime | None) -> str | None:
        return value.isoformat().replace("+00:00", "Z") if value is not None else None

    def sse(self) -> bytes:
        return f"event: health\ndata: {self.model_dump_json()}\n\n".encode()
