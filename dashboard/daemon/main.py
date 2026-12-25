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
from typing import TYPE_CHECKING, Any, Literal

import httpx
from dbus_fast.aio import MessageBus
from dbus_fast.constants import PropertyAccess
from dbus_fast.service import ServiceInterface, dbus_property, method, signal as dbus_signal
from httpx_sse import aconnect_sse

from dashboard.aiquota.models import AllQuotas
from dashboard.aiquota.render.view_model import AllQuotasView, to_view
from dashboard.cache import spend as spend_cache
from dashboard.cache.files import timestamp
from dashboard.cache.quota import QuotaCache
from dashboard.daemon.credentials import EphemeralTokenStore, SecretServiceTokenStore
from dashboard.daemon.oauth import AuthenticationRequiredError, Authenticator, OAuthConfig
from dashboard.dbus.session import (
    BUS_NAME,
    QUOTA,
    SESSION,
    SPEND,
    Address,
    Authentication,
    Connection,
    SessionStatus,
    StreamState,
)
from dashboard.health import Freshness, SourceHealth
from finance.plaid.spend.models import SpendView
from finance.plaid.spend.pace_history_models import PaceHistory
from util.network_monitor import NetworkMonitor

OIDC_ISSUER = os.environ.get("DASHBOARD_OIDC_ISSUER", "https://auth.allegedly.works/application/o/dashboard-desktop/")
OIDC_CLIENT_ID = os.environ.get("DASHBOARD_OIDC_CLIENT_ID", "dashboard-desktop")

API_URL = os.environ.get("DASHBOARD_API_URL", "https://dashboard.allegedly.works").rstrip("/")
HISTORY_PATH = "/api/spend/v1/pace-history"


if TYPE_CHECKING:
    DBusSnapshot = list[str]
    DBusString = str
    DBusDouble = float
else:
    # dbus-fast inspects runtime annotations for literal wire signatures.
    DBusSnapshot = "sss"
    DBusString = "s"
    DBusDouble = "d"

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)


class SessionInterface(ServiceInterface):
    def __init__(self, owner: DashboardDaemon) -> None:
        super().__init__(SESSION.interface)
        self.owner = owner

    @method(name="Login")
    def login(self) -> None:
        self.owner.start_login()

    @method(name="Refresh")
    async def refresh(self) -> None:
        await self.owner.refresh()

    @method(name="Logout")
    async def logout(self) -> None:
        await self.owner.logout()

    @method(name="GetStatus")
    def get_status(self) -> DBusString:
        return self.owner.status().model_dump_json()

    @method(name="GetSnapshot")
    def get_snapshot(self) -> DBusSnapshot:
        # All three values come from one turn of the event loop.
        return [self.owner.status().model_dump_json(), self.owner.quota.view_json, self.owner.spend.view_json]

    @method(name="WaitForLoad")
    async def wait_for_load(self) -> DBusString:
        return (await self.owner.wait_for_load()).model_dump_json()


class ViewInterface(ServiceInterface):
    def __init__(self, owner: ViewStream) -> None:
        super().__init__(owner.address.interface)
        self.owner = owner

    @method(name="GetView")
    def get_view(self) -> DBusString:
        return self.owner.view_json

    @dbus_property(access=PropertyAccess.READ, name="ObservedAt")
    def observed_at(self) -> DBusDouble:
        return self.owner.state().observed_at

    @dbus_property(access=PropertyAccess.READ, name="SourceHealth")
    def source_health(self) -> DBusString:
        return self.owner.state().source_health

    @dbus_property(access=PropertyAccess.READ, name="SourceDetail")
    def source_detail(self) -> DBusString:
        return self.owner.state().source_detail

    @dbus_property(access=PropertyAccess.READ, name="Freshness")
    def freshness(self) -> DBusString:
        return self.owner.state().freshness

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
    source: str
    bus_interface: ViewInterface

    def __init__(self, dashboard: DashboardDaemon) -> None:
        self.dashboard = dashboard
        self.auth = dashboard.auth
        self.http = dashboard.http
        self.last_attempt_at = 0.0
        self.status: Connection = "starting"
        self.health: SourceHealth | None = None
        self.observed_at = 0.0
        self.generated_at = 0.0
        self.received_at = 0.0
        self._has_session_view = False
        self._published: dict[str, Any] = {
            "Status": "starting",
            "LastError": "",
            "SourceHealth": "unknown",
            "SourceDetail": "",
            "Freshness": "unknown",
            "ObservedAt": 0.0,
        }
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

    def state(self) -> StreamState:
        # Views and health arrive as separate events. A first view establishes
        # connectivity but cannot settle Login or Refresh until health arrives.
        waiting = self.health.waiting if self.health else self.status == "live"
        return StreamState(
            status=self.status,
            error=self.error,
            last_attempt_at=self.last_attempt_at,
            next_retry_at=self.next_retry_at,
            observed_at=self.observed_at,
            generated_at=self.generated_at,
            received_at=self.received_at,
            source_health="waiting" if waiting else self.health.status if self.health else "unknown",
            source_detail=self.health.detail if self.health else "",
            freshness=self.freshness,
        )

    @property
    def freshness(self) -> Freshness | Literal["cached"]:
        if self.status != "live" or (self.health and self.health.status == "unavailable"):
            return "cached" if self.generated_at else Freshness.UNKNOWN
        return self.health.freshness if self.health else Freshness.UNKNOWN

    def _publish(self) -> None:
        state = self.state()
        values = {
            "Status": state.status,
            "LastError": state.error,
            "SourceHealth": state.source_health,
            "SourceDetail": state.source_detail,
            "ObservedAt": state.observed_at,
            "Freshness": state.freshness,
        }
        changed = {name: value for name, value in values.items() if self._published.get(name) != value}
        self._published = values
        if changed:
            self.bus_interface.emit_properties_changed(changed)
        self.dashboard.changed.set()

    def _set_status(self, status: Connection, error: str) -> None:
        self.status, self.error = status, error
        if status != "live":
            self.health = None
            self._has_session_view = False
        if status in ("offline", "authentication-required") and error:
            self._last_error_at = time.time()
            self._persist_cache()
        if status in ("authentication-required", "authorizing"):
            self._set_next_retry_at(0.0)
        self._publish()

    def accept_health(self, raw: str) -> None:
        if self.status in ("authorizing", "authentication-required"):
            return
        health = SourceHealth.model_validate_json(raw)
        if health.source != self.source:
            raise RuntimeError("Dashboard sent health for the wrong source")
        if health.status != "unavailable" and not self._has_session_view:
            raise RuntimeError("Dashboard sent health before the first view")
        self.health = health
        self._set_status("live", "")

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
                    self._set_status("offline", "The event stream closed")
                except AuthenticationRequiredError as exc:
                    self.dashboard.authentication_required(str(exc))
                    return
                except asyncio.CancelledError:
                    raise
                except Exception as exc:
                    message = _bounded_error(exc, self.auth.access_token)
                    logger.warning("%s connection failed: %s", self.address.interface, message)
                    self._set_status("offline", message)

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
        if self.status in ("authorizing", "authentication-required"):
            return
        self.receive(raw)
        self._has_session_view = True
        self._retry_delay = 2.0
        self.bus_interface.view_changed(self.view_json)
        self._set_status("live", "")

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
                        if event.event == "health":
                            self.accept_health(event.data)
                        elif event.event in ("view", "message") and event.data:
                            self.accept_event(event.data)
            except TimeoutError:
                return True
        return False


class QuotaStream(ViewStream):
    address = QUOTA
    endpoint = "/api/quota/v1/events"
    source = "quota"

    def __init__(self, dashboard: DashboardDaemon, quota_cache: QuotaCache) -> None:
        super().__init__(dashboard)
        self.cache = quota_cache
        self._cached: AllQuotas | None = None
        self._view_json = ""
        try:
            if cached := self.cache.read():
                view = to_view(cached.quotas)
                self._view_json = view.model_dump_json()
                self._cached = cached.quotas
                self.observed_at = view.observed_at.timestamp() if view.observed_at else 0
                self.generated_at = view.fetched_at.timestamp()
                self.received_at = cached.received_at
                self.status = "offline"
        except ValueError, TypeError, OverflowError, OSError:
            logger.warning("Ignoring unreadable quota cache")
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
        # The collector holds last successes in memory. On a cold start it
        # may have errors for accounts we still have on disk.
        if quotas == self._cached:
            self._view_json = raw
            return
        retained = quotas.retain_readings(self._cached)
        if retained != quotas:
            view = view.with_retained_readings(retained)
            raw = view.model_dump_json()
        # A presentation tick is not a newly received snapshot.
        if retained != self._cached:
            self.received_at = time.time()
            self.cache.write(retained, received_at=self.received_at)
            self._cached = retained
            self.observed_at = view.observed_at.timestamp() if view.observed_at else 0
            self.generated_at = view.fetched_at.timestamp()
        self._view_json = raw


class SpendStream(ViewStream):
    address = SPEND
    endpoint = "/api/spend/v2/events"
    source = "spend"

    def __init__(self, dashboard: DashboardDaemon, view_cache_path: Path) -> None:
        super().__init__(dashboard)
        self.view_cache_path = view_cache_path
        cached_view, metadata = spend_cache.read_cached_snapshot(self.view_cache_path)
        self.view: dict[str, Any] = cached_view or {
            "generated_at": None,
            "cards": [],
            "spending": {"status": "unconfigured"},
        }
        self._history = spend_cache.cached_history(metadata)
        self.last_attempt_at = timestamp(metadata.get("last_attempt_at"))
        self._last_error_at = timestamp(metadata.get("last_error_at"))
        self.received_at = timestamp(metadata.get("last_success_at"))
        if cached_view:
            self._set_times(SpendView.model_validate(cached_view))
            self.status = "offline"
        cached_error = metadata.get("last_error")
        self.error = cached_error if isinstance(cached_error, str) else ""
        self.bus_interface = SpendInterface(self)

    def receive(self, raw: str) -> None:
        view = json.loads(raw)
        try:
            self._set_view(view)
        except ValueError as exc:
            raise RuntimeError("Dashboard sent an invalid view event") from exc

    @property
    def view_json(self) -> str:
        return json.dumps(self.view, separators=(",", ":"))

    def _set_times(self, view: SpendView) -> None:
        self.generated_at = view.generated_at.timestamp()
        self.observed_at = view.observed_at.timestamp() if view.observed_at else 0

    def _set_view(self, view: dict[str, Any]) -> None:
        self._set_times(SpendView.model_validate(view))
        self.view = view
        if view["spending"]["status"] == "unconfigured":
            self._history = None
        self.received_at = time.time()
        self._last_error_at = 0.0
        self._persist_cache()

    def _persist_cache(self) -> None:
        if self.view["generated_at"] is None:
            return
        spend_cache.write_cached_snapshot(
            self.view_cache_path,
            self.view,
            pace_history=self._history,
            last_attempt_at=self.last_attempt_at,
            last_error=self.error if self.status in ("offline", "authentication-required") else "",
            last_error_at=self._last_error_at,
            last_success_at=self.received_at,
        )

    async def get_pace_history(self) -> str:
        """Never wait for the network while serving a disconnected view."""
        if self.state().loaded:
            view = self.view
            try:
                history = await self._fetch_history()
            except AuthenticationRequiredError as exc:
                if self.state().loaded:
                    self.dashboard.authentication_required(str(exc))
            except Exception:
                if self._history is None:
                    raise
                logger.warning("Pace history refresh failed, using cached history")
            else:
                # An older in-flight request must not repopulate a superseded view's cache.
                if self.view is view and self.state().loaded:
                    self._history = history
                    self._persist_cache()
                    return history.model_dump_json()
        if self._history is None:
            return "null"
        return json.dumps({**self._history.model_dump(mode="json"), "cached": True})

    async def _fetch_history(self) -> PaceHistory:
        token = await self.auth.access_token_for_api()
        url = f"{API_URL}{HISTORY_PATH}"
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
        self._authentication: Authentication = "unknown"
        self.changed = asyncio.Event()
        self._actions = asyncio.Lock()
        self.session = SessionInterface(self)
        self.spend = SpendStream(self, view_cache_path or spend_cache.view_cache_path())
        self.quota = QuotaStream(self, quota_cache or QuotaCache())
        self.streams: tuple[ViewStream, ...] = (self.quota, self.spend)

    def status(self) -> SessionStatus:
        authentication = self._authentication
        if (
            authentication == "unknown"
            and self.auth.access_token
            and self.auth.access_token_expires_at > time.monotonic()
        ):
            authentication = "signed-in"
        return SessionStatus(authentication=authentication, quota=self.quota.state(), spend=self.spend.state())

    async def wait_for_load(self) -> SessionStatus:
        # Browser authorization has its own timeout. Start the load deadline after that.
        try:
            async with asyncio.timeout(360):
                while self.status().authentication == "authorizing":
                    self.changed.clear()
                    await self.changed.wait()
            async with asyncio.timeout(30):
                while any(stream.state().loading for stream in self.streams):
                    self.changed.clear()
                    await self.changed.wait()
        except TimeoutError:
            pass
        return self.status()

    def authentication_required(self, message: str) -> None:
        self._authentication = "authentication-required"
        for stream in self.streams:
            if stream.stream_task is not None and stream.stream_task is not asyncio.current_task():
                stream.stream_task.cancel()
            stream._set_status("authentication-required", message)

    async def refresh(self) -> None:
        async with self._actions:
            if self.login_task and not self.login_task.done():
                return
            await asyncio.gather(*(stream.stop_stream() for stream in self.streams))
            self.start_streams()

    async def logout(self) -> None:
        async with self._actions:
            if self.login_task is not None:
                self.login_task.cancel()
                await asyncio.gather(self.login_task, return_exceptions=True)
            await asyncio.gather(*(stream.stop_stream() for stream in self.streams))
            self.authentication_required("")
            await self.auth.logout()

    async def connect_bus(self) -> None:
        self.bus = await MessageBus().connect()
        self.bus.export(SESSION.path, self.session)
        for stream in self.streams:
            self.bus.export(stream.address.path, stream.bus_interface)
        await self.bus.request_name(BUS_NAME)

    def network_online(self) -> None:
        for stream in self.streams:
            stream.network_online()

    def start_streams(self) -> None:
        self._authentication = "unknown"
        for stream in self.streams:
            stream._set_status("connecting", "")
            stream._ensure_stream_task()

    def start_login(self) -> None:
        if self._actions.locked():
            raise RuntimeError("Dashboard session change already in progress")
        if self.login_task is None or self.login_task.done():
            self._authentication = "authorizing"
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
            self.authentication_required(message)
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
