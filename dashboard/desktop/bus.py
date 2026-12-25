"""Session bus addresses shared by the two dashboard views."""

import os
from dataclasses import dataclass
from typing import Any

from dbus_fast import Message
from dbus_fast.aio import MessageBus
from dbus_fast.constants import MessageType
from dbus_fast.errors import DBusError, InvalidAddressError

BUS_NAME = "works.allegedly.Dashboard"
API_URL = os.environ.get("DASHBOARD_API_URL", "https://dashboard.allegedly.works").rstrip("/")
BUS_ERRORS = (DBusError, InvalidAddressError, OSError, RuntimeError, EOFError)


def machine_token() -> str | None:
    """An explicitly supplied credential must never fall back to the desktop session."""
    token = os.environ.get("DASHBOARD_BEARER_TOKEN")
    if token is not None and (not token or not token.isascii() or not token.isprintable() or " " in token):
        raise RuntimeError("Invalid DASHBOARD_BEARER_TOKEN")
    return token


def require_desktop() -> None:
    if machine_token() is not None:
        raise RuntimeError("Unset DASHBOARD_BEARER_TOKEN to use the desktop session")


@dataclass(frozen=True)
class Address:
    path: str
    interface: str

    async def _request(self, bus: MessageBus, request: Message) -> list[Any]:
        reply = await bus.call(request)
        if reply is None:
            raise RuntimeError("Dashboard returned no reply")
        if reply.message_type == MessageType.ERROR:
            if reply.error_name == "org.freedesktop.DBus.Error.ServiceUnknown":
                raise RuntimeError("the dashboard desktop service is not running in this user session")
            raise RuntimeError(str(reply.body[0]) if reply.body else reply.error_name)
        return reply.body

    async def call(self, bus: MessageBus, member: str) -> list[Any]:
        return await self._request(
            bus, Message(destination=BUS_NAME, path=self.path, interface=self.interface, member=member)
        )

    async def get(self, bus: MessageBus, name: str) -> str:
        reply = await self._request(
            bus,
            Message(
                destination=BUS_NAME,
                path=self.path,
                interface="org.freedesktop.DBus.Properties",
                member="Get",
                signature="ss",
                body=[self.interface, name],
            ),
        )
        value = reply[0].value
        if not isinstance(value, str):
            raise RuntimeError(f"Dashboard returned an invalid {name} property")
        return value


QUOTA = Address("/works/allegedly/Dashboard/Quota", f"{BUS_NAME}.Quota1")
SPEND = Address("/works/allegedly/Dashboard/Spend", f"{BUS_NAME}.Spend1")
