"""Shared desktop session and stream state, including the D-Bus wire contract."""

import time
from dataclasses import dataclass
from typing import Any, Literal

from dbus_fast import Message
from dbus_fast.aio import MessageBus
from dbus_fast.constants import MessageType
from dbus_fast.errors import DBusError, InvalidAddressError
from pydantic import BaseModel, ConfigDict

from dashboard.aiquota.render.format import format_age
from dashboard.health import Freshness, HealthStatus

BUS_NAME = "works.allegedly.Dashboard"
BUS_ERRORS = (DBusError, InvalidAddressError, OSError, RuntimeError, EOFError)
type Connection = Literal["starting", "connecting", "live", "offline", "authorizing", "authentication-required"]


class StreamState(BaseModel):
    model_config = ConfigDict(frozen=True, allow_inf_nan=False)
    status: Connection
    error: str = ""
    source_health: HealthStatus | Literal["unknown", "waiting"] = "unknown"
    source_detail: str = ""
    freshness: Freshness | Literal["cached"] = Freshness.UNKNOWN
    # Unix seconds. Zero means the corresponding clock is unknown.
    observed_at: float = 0
    generated_at: float = 0
    received_at: float = 0
    last_attempt_at: float = 0
    next_retry_at: float = 0

    @property
    def loaded(self) -> bool:
        """This connection has delivered a usable view, possibly with partial or stale data."""
        return self.status == "live" and self.source_health not in ("unavailable", "waiting")

    @property
    def loading(self) -> bool:
        return self.source_health == "waiting" or (self.status in ("starting", "connecting") and not self.error)

    @property
    def prompt(self) -> str:
        if self.status == "authentication-required":
            return "Run `dashboard login` to sign in."
        if self.status == "authorizing":
            return "Finish signing in to Dashboard in your browser."
        return ""

    @property
    def detail(self) -> str:
        error = "" if self.prompt and self.error == "Dashboard needs you to sign in" else self.error
        return " · ".join(filter(None, (error, self.source_detail if self.source_health != "healthy" else "")))

    def notice(self, *, shared: str = "", include_prompt: bool = True) -> str:
        parts = [self.prompt] if include_prompt and self.prompt else []
        if self.loading:
            parts.append("loading")
        elif self.status == "offline":
            parts.append("offline")
        elif self.source_health in ("unavailable", "degraded"):
            parts.append(f"source {self.source_health}")
        if self.freshness == "stale":
            parts.append("stale")
        if not self.loaded:
            if self.observed_at or self.generated_at:
                parts.append("cached data")
            else:
                parts.append("no cached data")
        if self.observed_at and (not self.loaded or self.freshness == "stale"):
            age = format_age(max(0, time.time() - self.observed_at))
            parts.append(f"oldest reading {age} ago")
        elif not self.loaded and self.generated_at:
            parts.append("observation time unknown")
        if self.detail and self.detail != shared:
            parts.append(self.detail)
        return " · ".join(parts)


type Authentication = Literal["unknown", "authorizing", "authentication-required", "signed-in"]


class SessionStatus(BaseModel):
    authentication: Authentication
    quota: StreamState
    spend: StreamState


@dataclass(frozen=True)
class Address:
    path: str
    interface: str

    async def call(self, bus: MessageBus, member: str) -> list[Any]:
        request = Message(destination=BUS_NAME, path=self.path, interface=self.interface, member=member)
        reply = await bus.call(request)
        if reply is None:
            raise RuntimeError("Dashboard returned no reply")
        if reply.message_type == MessageType.ERROR:
            if reply.error_name == "org.freedesktop.DBus.Error.ServiceUnknown":
                raise RuntimeError("the dashboard desktop service is not running in this user session")
            raise RuntimeError(str(reply.body[0]) if reply.body else reply.error_name)
        return reply.body


SESSION = Address("/works/allegedly/Dashboard", f"{BUS_NAME}.Session1")
QUOTA = Address(f"{SESSION.path}/Quota", f"{BUS_NAME}.Quota1")
SPEND = Address(f"{SESSION.path}/Spend", f"{BUS_NAME}.Spend1")


@dataclass(frozen=True)
class Snapshot:
    session: SessionStatus
    quota: str
    spend: str

    @classmethod
    async def read(cls, bus: MessageBus) -> Snapshot:
        status, quota, spend = await SESSION.call(bus, "GetSnapshot")
        return cls(SessionStatus.model_validate_json(status), quota, spend)
