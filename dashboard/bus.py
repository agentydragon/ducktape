"""Shared desktop session and stream state, including the D-Bus wire contract."""

import os
import time
from dataclasses import dataclass
from typing import Any, Literal

from dbus_fast import Message
from dbus_fast.aio import MessageBus
from dbus_fast.constants import MessageType
from dbus_fast.errors import DBusError, InvalidAddressError
from pydantic import BaseModel, ConfigDict

from aiquota.render.format import format_age
from dashboard.health import Freshness, HealthStatus

BUS_NAME = "works.allegedly.Dashboard"
API_URL = os.environ.get("DASHBOARD_API_URL", "https://dashboard.allegedly.works").rstrip("/")
BUS_ERRORS = (DBusError, InvalidAddressError, OSError, RuntimeError, EOFError)
type Connection = Literal["starting", "connecting", "live", "offline", "authorizing", "authentication-required"]


def machine_token() -> str | None:
    """An explicitly supplied credential must never fall back to the desktop session."""
    token = os.environ.get("DASHBOARD_BEARER_TOKEN")
    if token is not None and (not token or not token.isascii() or not token.isprintable() or " " in token):
        raise RuntimeError("Invalid DASHBOARD_BEARER_TOKEN")
    return token


def require_desktop() -> None:
    if machine_token() is not None:
        raise RuntimeError("Unset DASHBOARD_BEARER_TOKEN to use the desktop session")


class StreamState(BaseModel):
    model_config = ConfigDict(frozen=True, allow_inf_nan=False)
    status: Connection
    error: str = ""
    source_health: HealthStatus | Literal["unknown", "waiting"] = "unknown"
    source_detail: str = ""
    freshness: Freshness | Literal["cached"] = Freshness.UNKNOWN
    observed_at: float = 0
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
        if self.observed_at and (not self.loaded or self.freshness == "stale"):
            age = format_age(max(0, time.time() - self.observed_at))
            parts.append(f"{'observed' if self.loaded else 'cached'} {age} ago")
        elif not self.observed_at and not self.loaded:
            parts.append("no cached data")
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
