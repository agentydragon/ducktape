"""Session bus addresses shared by the two dashboard views."""

import asyncio
import os
from dataclasses import dataclass
from typing import Any

from dbus_fast import Message, Variant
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
class StreamState:
    status: str
    error: str = ""

    @property
    def live(self) -> bool:
        return self.status in ("connected", "ready")

    @property
    def loading(self) -> bool:
        return self.status in ("starting", "connecting") and not self.error

    @property
    def prompt(self) -> str:
        if self.status == "authentication-required":
            return "Run `dashboard login` to sign in."
        if self.status == "authorizing":
            return "Finish signing in to Dashboard in your browser."
        return ""

    @property
    def detail(self) -> str:
        if self.status == "authentication-required" and self.error == "Dashboard needs you to sign in":
            return ""
        return self.error

    @property
    def message(self) -> str:
        return " ".join(filter(None, (self.prompt, self.detail))) or self.status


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

    async def state(self, bus: MessageBus) -> StreamState:
        # Read both properties together so a transition cannot pair a new error with the previous status.
        reply = await self._request(
            bus,
            Message(
                destination=BUS_NAME,
                path=self.path,
                interface="org.freedesktop.DBus.Properties",
                member="GetAll",
                signature="s",
                body=[self.interface],
            ),
        )
        if not reply or not isinstance(reply[0], dict):
            raise RuntimeError("Dashboard returned invalid stream properties")

        def field(name: str) -> str:
            prop = reply[0].get(name)
            if not isinstance(prop, Variant) or not isinstance(prop.value, str):
                raise RuntimeError(f"Dashboard returned an invalid {name} property")
            return prop.value

        return StreamState(field("Status"), field("LastError"))


QUOTA = Address("/works/allegedly/Dashboard/Quota", f"{BUS_NAME}.Quota1")
SPEND = Address("/works/allegedly/Dashboard/Spend", f"{BUS_NAME}.Spend1")

# Allow time for the five-minute browser callback, discovery and token exchange.
_SIGN_IN_SECONDS = 360
_INITIAL_LOAD_SECONDS = 30


async def login_and_load(bus: MessageBus) -> None:
    """Wait for both first events. GNOME can still start Login without waiting."""
    await QUOTA.call(bus, "Login")
    print("Finish signing in to Dashboard in your browser.", flush=True)
    states: dict[str, StreamState] = {}
    loading = False
    try:
        async with asyncio.timeout(_SIGN_IN_SECONDS) as deadline:
            while True:
                states = {"Quotas": await QUOTA.state(bus), "Spending": await SPEND.state(bus)}
                if all(state.live for state in states.values()):
                    print("Signed in. Quotas and spending loaded.")
                    return
                if not any(state.status == "authorizing" for state in states.values()):
                    if not any(state.loading for state in states.values()):
                        break
                    if not loading:
                        loading = True
                        deadline.reschedule(asyncio.get_running_loop().time() + _INITIAL_LOAD_SECONDS)
                        print("Loading quotas and spending…", flush=True)
                await asyncio.sleep(0.25)
    except TimeoutError as exc:
        if not deadline.expired():
            raise
        if not loading:
            raise RuntimeError("Timed out waiting for Dashboard sign-in. Check `dashboard status`.") from exc

    if all(state.status == "authentication-required" for state in states.values()):
        raise RuntimeError(states["Quotas"].error or "Dashboard sign-in failed")
    problems = [
        f"{label}: {state.detail or ('still loading' if state.loading else state.status)}"
        for label, state in states.items()
        if not state.live
    ]
    raise RuntimeError(". ".join([*problems, "Check `dashboard status`."]))
