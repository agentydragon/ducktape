"""One login and independent quota and spending streams on the user session bus."""

import argparse
import asyncio
import contextlib
import json
import logging
import os
import signal
import time
from abc import ABC, abstractmethod
from pathlib import Path
from typing import TYPE_CHECKING, Any

import httpx
from dbus_fast.aio import MessageBus
from dbus_fast.constants import PropertyAccess
from dbus_fast.service import ServiceInterface, dbus_property, method, signal as dbus_signal
from httpx_sse import aconnect_sse

from aiquota.cache import QuotaCache
from aiquota.models import AllQuotas
from aiquota.render.view_model import AllQuotasView, to_view
from finance.plaid.spend.desktop import cache
from finance.plaid.spend.pace_history_models import PaceHistory
from util.network_monitor import NetworkMonitor

from .bus import API_URL, BUS_NAME, QUOTA, SPEND, Address
from .credentials import EphemeralTokenStore, SecretServiceTokenStore
from .oauth import AuthenticationRequiredError, Authenticator, OAuthConfig

OIDC_ISSUER = os.environ.get("DASHBOARD_OIDC_ISSUER", "https://auth.allegedly.works/application/o/dashboard-desktop/")
OIDC_CLIENT_ID = os.environ.get("DASHBOARD_OIDC_CLIENT_ID", "dashboard-desktop")

if TYPE_CHECKING:
    DBusString = str
    DBusDouble = float
else:
    # dbus-fast inspects runtime annotations for literal wire signatures.
    DBusString = "s"
    DBusDouble = "d"

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)


class ViewInterface(ServiceInterface):
    def __init__(self, owner: ViewStream) -> None:
        super().__init__(owner.address.interface)
        self.owner = owner

    @method(name="GetView")
    def get_view(self) -> DBusString:
        return self.owner.view_json

    @method(name="Login")
    def login(self) -> None:
        self.owner.dashboard.start_login()

    @dbus_property(access=PropertyAccess.READ, name="Status")
    def status(self) -> DBusString:
        return self.owner.status

    @dbus_property(access=PropertyAccess.READ, name="LastError")
    def last_error(self) -> DBusString:
        return self.owner.error or ""

    @dbus_property(access=PropertyAccess.READ, name="LastAttemptAt")
    def last_attempt_at(self) -> DBusDouble:
        return self.owner.last_attempt_at

    @dbus_property(access=PropertyAccess.READ, name="NextRetryAt")
    def next_retry_at(self) -> DBusDouble:
        return self.owner.next_retry_at

    @dbus_signal(name="ViewChanged")
    def view_changed(self, view: DBusString) -> DBusString:
        return view


class SpendInterface(ViewInterface):
    def __init__(self, owner: SpendStream) -> None:
        super().__init__(owner)
        self.spend = owner

    @method(name="GetPaceHistory")
    async def get_pace_history(self) -> DBusString:
        return await self.spend.get_pace_history()


def _bounded_error(exc: Exception, token: str | None) -> str:
    if isinstance(exc, httpx.LocalProtocolError):
        return "Invalid dashboard HTTP request"
    detail = str(exc)
    if token:
        detail = detail.replace(token, "[redacted]")
    message = " ".join(detail.splitlines())
    return (message or type(exc).__name__)[:400]


class ViewStream(ABC):
    address: Address
    endpoint: str
    ready_status: str
    failure_status: str
    bus_interface: ViewInterface

    def __init__(self, dashboard: DashboardDaemon) -> None:
        self.dashboard = dashboard
        self.auth = dashboard.auth
        self.http = dashboard.http
        self.last_attempt_at = 0.0
        self.status = "starting"
        self.error = ""
        self.next_retry_at = 0.0
        self.stream_task: asyncio.Task[None] | None = None
        self._retry_delay = 2.0
        self._refreshed_after_401 = False
        self._network_wake = asyncio.Event()
        self.shutting_down = False

    @property
    @abstractmethod
    def view_json(self) -> str: ...

    @abstractmethod
    def receive(self, raw: str) -> None: ...

    def _persist_cache(self) -> None:
        """Only spending stores transport metadata."""
        return

    async def stop_stream(self) -> None:
        if self.stream_task is not None:
            self.stream_task.cancel()
            await asyncio.gather(self.stream_task, return_exceptions=True)
            self.stream_task = None

    def _ensure_stream_task(self) -> None:
        if self.shutting_down or self.status in ("authentication-required", "authorizing"):
            return
        if self.stream_task is None or self.stream_task.done():
            self.stream_task = asyncio.create_task(self._stream_forever())

    def network_online(self) -> None:
        """Wake a pending retry or interrupt a stream that stalled while offline."""
        self._network_wake.set()

    def _set_status(self, status: str, error: str) -> None:
        changed: dict[str, str] = {}
        if status != self.status:
            self.status = status
            changed["Status"] = status
        if error != self.error:
            self.error = error
            changed["LastError"] = error
        if status in ("error", "authentication-required") and error:
            self._last_error_at = time.time()
            self._persist_cache()
        if status in ("authentication-required", "authorizing"):
            self._set_next_retry_at(0.0)
        if changed:
            self.bus_interface.emit_properties_changed(changed)

    def _set_last_attempt_at(self, timestamp: float) -> None:
        if timestamp == self.last_attempt_at:
            return
        self.last_attempt_at = timestamp
        self._persist_cache()
        self.bus_interface.emit_properties_changed({"LastAttemptAt": timestamp})

    def _set_next_retry_at(self, timestamp: float) -> None:
        if timestamp == self.next_retry_at:
            return
        self.next_retry_at = timestamp
        self.bus_interface.emit_properties_changed({"NextRetryAt": timestamp})

    async def _stream_forever(self) -> None:
        try:
            while not self.shutting_down:
                if self.status in ("authentication-required", "authorizing"):
                    return
                self._network_wake.clear()
                self._set_status("connecting", "")
                self._set_last_attempt_at(time.time())
                self._set_next_retry_at(0.0)
                try:
                    if await self._consume_or_network_wake():
                        continue
                    if self.shutting_down:
                        return
                    self._set_status("connecting", "The event stream closed; reconnecting")
                except AuthenticationRequiredError as exc:
                    self._set_status("authentication-required", str(exc))
                    return
                except asyncio.CancelledError:
                    raise
                except Exception as exc:
                    message = _bounded_error(exc, self.auth.access_token)
                    logger.warning("%s connection failed: %s", self.address.interface, message)
                    self._set_status(self.failure_status, message)

                if self.shutting_down or self.status in ("authentication-required", "authorizing"):
                    return
                delay = self._retry_delay
                self._set_next_retry_at(time.time() + delay)
                if await self._wait_for_retry_or_network(delay):
                    if self.shutting_down:
                        return
                    continue
                self._retry_delay = min(self._retry_delay * 2, 60.0)
        finally:
            self._set_next_retry_at(0.0)

    async def _consume_or_network_wake(self) -> bool:
        """Return when the stream ends or network recovery cancels its current connection."""
        consume_task = asyncio.create_task(self._consume_events())
        wake_task = asyncio.create_task(self._network_wake.wait())
        try:
            done, _ = await asyncio.wait((consume_task, wake_task), return_when=asyncio.FIRST_COMPLETED)
            if consume_task in done:
                result = consume_task.result()
                if wake_task in done:
                    self._network_wake.clear()
                    return True
                return result

            self._network_wake.clear()
            self._set_status("connecting", "Network is back; reconnecting")
            consume_task.cancel()
            await asyncio.gather(consume_task, return_exceptions=True)
            return True
        finally:
            if not wake_task.done():
                wake_task.cancel()
            if not consume_task.done():
                consume_task.cancel()
            await asyncio.gather(consume_task, wake_task, return_exceptions=True)

    async def _wait_for_retry_or_network(self, delay: float) -> bool:
        """Return true when network recovery interrupts the scheduled retry delay."""
        try:
            await asyncio.wait_for(self._network_wake.wait(), timeout=delay)
        except TimeoutError:
            return False
        self._network_wake.clear()
        return True

    def accept_event(self, raw: str) -> None:
        # An old stream may still deliver an event while login cancels it.
        if self.status == "authorizing":
            return
        self.receive(raw)
        self._retry_delay = 2.0
        self.bus_interface.view_changed(self.view_json)
        self._set_status(self.ready_status, "")

    async def _consume_events(self) -> bool:
        """Consume one stream; return true when a refreshed token should reconnect immediately."""
        token = await self.auth.access_token_for_api()
        # A concurrent pace-history request can refresh the token while this connection opens.
        deadline = self.auth.access_token_expires_at - 30
        async with aconnect_sse(
            self.http, "GET", f"{API_URL}{self.endpoint}", headers={"Authorization": f"Bearer {token}"}
        ) as source:
            if source.response.status_code == 401:
                # One forced refresh covers a token revoked mid-stream. A second 401 in a row means the
                # server rejects fresh tokens; fail so the caller backs off instead of reconnecting at once.
                if self._refreshed_after_401:
                    self._refreshed_after_401 = False
                    raise RuntimeError("Dashboard rejected a freshly issued access token")
                self._refreshed_after_401 = True
                await self.auth.access_token_for_api(rejected_token=token)
                return True
            self._refreshed_after_401 = False
            source.response.raise_for_status()
            # Keepalives and view updates must not postpone renewal of this connection's bearer.
            try:
                async with asyncio.timeout(max(1.0, deadline - time.monotonic())):
                    async for event in source.aiter_sse():
                        if self.shutting_down:
                            return False
                        if event.event not in ("view", "message") or not event.data:
                            continue
                        self.accept_event(event.data)
            except TimeoutError:
                return True
        return False


class QuotaStream(ViewStream):
    address = QUOTA
    endpoint = "/api/quota/v1/events"
    ready_status = "connected"
    failure_status = "disconnected"

    def __init__(self, dashboard: DashboardDaemon, quota_cache: QuotaCache) -> None:
        super().__init__(dashboard)
        self.cache = quota_cache
        self._cached = self.cache.read()
        self._view_json = to_view(self._cached).model_dump_json() if self._cached else ""
        self.bus_interface = ViewInterface(self)

    @property
    def view_json(self) -> str:
        return self._view_json

    def receive(self, raw: str) -> None:
        try:
            view = AllQuotasView.model_validate_json(raw)
            quotas = AllQuotas.model_validate(view, from_attributes=True)
        except ValueError as exc:
            raise RuntimeError("Dashboard sent an invalid quota event") from exc
        # Per-second presentation updates are forwarded, but don't churn the raw cache.
        if quotas != self._cached:
            self.cache.write(quotas)
            self._cached = quotas
        self._view_json = raw


class SpendStream(ViewStream):
    address = SPEND
    endpoint = "/api/spend/v2/events"
    ready_status = "ready"
    failure_status = "error"

    def __init__(self, dashboard: DashboardDaemon, view_cache_path: Path) -> None:
        super().__init__(dashboard)
        self.view_cache_path = view_cache_path
        cached_view, metadata = cache.read_cached_snapshot(self.view_cache_path)
        self.view: dict[str, Any] = cached_view or {
            "generated_at": None,
            "cards": [],
            "spending": {"status": "unconfigured"},
        }
        self._history = cache.cached_history(metadata)
        self.last_attempt_at = float(metadata.get("last_attempt_at", 0.0) or 0.0)
        self._last_error_at = float(metadata.get("last_error_at", 0.0) or 0.0)
        self._last_success_at = float(metadata.get("last_success_at", 0.0) or 0.0)
        self.status = "offline" if self.view.get("generated_at") is not None else "starting"
        cached_error = metadata.get("last_error")
        self.error = cached_error if isinstance(cached_error, str) else ""
        self.bus_interface = SpendInterface(self)

    def receive(self, raw: str) -> None:
        view = json.loads(raw)
        if not cache.valid_view(view):
            raise RuntimeError("Dashboard sent an invalid view event")
        self._set_view(view)

    @property
    def view_json(self) -> str:
        return json.dumps(self.view, separators=(",", ":"))

    def _set_view(self, view: dict[str, Any]) -> None:
        self.view = view
        if view["spending"]["status"] == "unconfigured":
            self._history = None
        self._last_success_at = time.time()
        self._last_error_at = 0.0
        self._persist_cache()

    def _persist_cache(self) -> None:
        if self.view["generated_at"] is None:
            return
        cache.write_cached_snapshot(
            self.view_cache_path,
            self.view,
            pace_history=self._history,
            last_attempt_at=self.last_attempt_at,
            last_error=self.error if self.status in ("error", "authentication-required") else "",
            last_error_at=self._last_error_at,
            last_success_at=self._last_success_at,
        )

    async def get_pace_history(self) -> str:
        """Never wait for the network while serving a disconnected view."""
        if self.status == "ready":
            view = self.view
            try:
                history = await self._fetch_history()
            except Exception:
                if self._history is None:
                    raise
                logger.warning("Pace history refresh failed, using cached history")
            else:
                # An older in-flight request must not repopulate a superseded view's cache.
                if self.view is view:
                    self._history = history
                    self._persist_cache()
                    return history.model_dump_json()
        if self._history is None:
            return "null"
        return json.dumps({**self._history.model_dump(mode="json"), "cached": True})

    async def _fetch_history(self) -> PaceHistory:
        token = await self.auth.access_token_for_api()
        url = f"{API_URL}/api/spend/v1/pace-history"
        response = await self.http.get(url, headers={"Authorization": f"Bearer {token}"}, timeout=15)
        if response.status_code == 401:
            token = await self.auth.access_token_for_api(rejected_token=token)
            response = await self.http.get(url, headers={"Authorization": f"Bearer {token}"}, timeout=15)
        response.raise_for_status()
        return PaceHistory.model_validate_json(response.content)


class DashboardDaemon:
    def __init__(
        self,
        *,
        ephemeral_credentials: bool = False,
        view_cache_path: Path | None = None,
        quota_cache: QuotaCache | None = None,
    ) -> None:
        self.token_store = EphemeralTokenStore() if ephemeral_credentials else SecretServiceTokenStore()
        self.http = httpx.AsyncClient(
            # The server sends a keepalive every 15 seconds. Detect silent disconnects too.
            timeout=httpx.Timeout(connect=15, read=45, write=15, pool=15),
            follow_redirects=False,
        )
        self.auth = Authenticator(
            OAuthConfig(issuer=OIDC_ISSUER, client_id=OIDC_CLIENT_ID), self.http, self.token_store
        )
        self.bus: MessageBus | None = None
        self.login_task: asyncio.Task[None] | None = None
        self.spend = SpendStream(self, view_cache_path or cache.view_cache_path())
        self.quota = QuotaStream(self, quota_cache or QuotaCache())
        self.streams: tuple[ViewStream, ...] = (self.quota, self.spend)

    async def connect_bus(self) -> None:
        self.bus = await MessageBus().connect()
        for stream in self.streams:
            self.bus.export(stream.address.path, stream.bus_interface)
        await self.bus.request_name(BUS_NAME)

    def network_online(self) -> None:
        for stream in self.streams:
            stream.network_online()

    def start_streams(self) -> None:
        for stream in self.streams:
            stream._set_status("connecting", "")
            stream._ensure_stream_task()

    def start_login(self) -> None:
        if self.login_task is None or self.login_task.done():
            # Invalidate the previous session's ready states before replying to Login.
            for stream in self.streams:
                stream._set_status("authorizing", "")
            self.login_task = asyncio.create_task(self._login())

    async def _login(self) -> None:
        await asyncio.gather(*(stream.stop_stream() for stream in self.streams))
        try:
            await self.auth.login()
        except Exception as exc:
            message = _bounded_error(exc, self.auth.access_token)
            for stream in self.streams:
                stream._set_status("authentication-required", message)
            return
        self.start_streams()

    async def close(self) -> None:
        if self.login_task is not None:
            self.login_task.cancel()
            await asyncio.gather(self.login_task, return_exceptions=True)
        for stream in self.streams:
            stream.shutting_down = True
        await asyncio.gather(*(stream.stop_stream() for stream in self.streams))
        if self.bus is not None:
            self.bus.disconnect()
        await self.http.aclose()


async def run(*, ephemeral_credentials: bool = False) -> None:
    daemon = DashboardDaemon(ephemeral_credentials=ephemeral_credentials)
    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for signum in (signal.SIGINT, signal.SIGTERM):
        loop.add_signal_handler(signum, stop.set)

    try:
        await daemon.connect_bus()
        async with NetworkMonitor(on_online=daemon.network_online):
            daemon.start_streams()
            await stop.wait()
    finally:
        await daemon.close()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--ephemeral-credentials", action="store_true", help="keep refresh credentials in memory for this session"
    )
    args = parser.parse_args()
    with contextlib.suppress(KeyboardInterrupt):
        asyncio.run(run(ephemeral_credentials=args.ephemeral_credentials))


if __name__ == "__main__":
    main()
