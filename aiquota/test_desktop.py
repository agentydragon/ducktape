import asyncio
import json
import time
import traceback
from collections.abc import AsyncIterator, Callable
from datetime import UTC, datetime
from pathlib import Path
from typing import cast

import httpx
import pytest
import pytest_bazel
from dbus_fast import Variant
from httpx_sse import ServerSentEvent
from pydantic import SecretStr
from python.runfiles import Runfiles

from aiquota.cache import QuotaCache
from aiquota.config import Config, RemoteAPISettings
from aiquota.desktop import BASE_RETRY_SECONDS, QuotaDaemon, SSEProtocolError, _bounded_error
from aiquota.models import AllQuotas
from gnome.testing.view_daemon import ViewSignals, assert_daemon_interface
from util.net import listen_tcp

NOW = datetime(2026, 10, 18, 12, tzinfo=UTC)


def view_payload() -> dict[str, object]:
    fetch = {
        "fetched_at": NOW.isoformat(),
        "result": {
            "kind": "success",
            "windows": [{"used_percent": 42, "reset_seconds": 3600, "window_seconds": 18000}],
        },
    }
    return {
        "fetched_at": NOW.isoformat(),
        "providers": [
            {
                "provider": "codex",
                "display": {"source": "current", "observed_at": fetch["fetched_at"], "result": fetch["result"]},
                "last_output": fetch,
                "last_success": fetch,
                "currently_over_plan": True,
                "extra_status": "active",
                "paid_credits_active": False,
                "display_windows": [],
                "summary_tint": "unknown",
                "summary_index": None,
                "burn": {
                    "in_peak": True,
                    "multiplier": 2,
                    "peak_multiplier": 2,
                    "applies_to": "codex",
                    "upcoming": [{"start": NOW.isoformat(), "end": NOW.isoformat()}],
                },
            }
        ],
    }


def sse_view(payload: dict[str, object] | None = None) -> bytes:
    serialized = json.dumps(payload or view_payload(), separators=(",", ":"))
    return f"event:view\ndata:{serialized}\n\n".encode()


class OneChunkStream(httpx.AsyncByteStream):
    def __init__(self, chunk: bytes) -> None:
        self.chunk = chunk

    async def __aiter__(self) -> AsyncIterator[bytes]:
        yield self.chunk

    async def aclose(self) -> None:
        return None


def install_network_monitor(monkeypatch: pytest.MonkeyPatch) -> list[Callable[[], None]]:
    online_callbacks: list[Callable[[], None]] = []

    class FakeNetworkMonitor:
        def __init__(self, on_online: Callable[[], None]) -> None:
            online_callbacks.append(on_online)

        async def __aenter__(self) -> FakeNetworkMonitor:
            return self

        async def __aexit__(self, *_args: object) -> None:
            return None

    monkeypatch.setattr("aiquota.desktop.NetworkMonitor", FakeNetworkMonitor)
    return online_callbacks


@pytest.fixture
async def quota_daemon(tmp_path: Path) -> AsyncIterator[QuotaDaemon]:
    cache = QuotaCache(tmp_path / "quotas.json")
    daemon = QuotaDaemon(Config(remote_api=RemoteAPISettings(url="https://example.test")), cache=cache)
    try:
        yield daemon
    finally:
        await daemon.http.aclose()


def test_packaged_extension_matches_daemon(quota_daemon: QuotaDaemon, runfiles: Runfiles) -> None:
    assert_daemon_interface(quota_daemon.bus_interface, runfiles.root())


def test_view_event_updates_dbus_and_raw_offline_cache(quota_daemon: QuotaDaemon) -> None:
    recorder = ViewSignals(quota_daemon.bus_interface)
    payload = view_payload()
    raw_json = json.dumps(payload, separators=(",", ":"))
    assert quota_daemon.accept_event(ServerSentEvent(event="view", data=raw_json))

    assert json.loads(quota_daemon.view_json) == payload
    assert quota_daemon.status == "connected"
    assert quota_daemon.last_attempt_at == 0
    assert quota_daemon.next_retry_at == 0
    cached = quota_daemon.cache.read()
    assert cached is not None
    assert cached.providers[0].provider == "codex"
    assert quota_daemon.retry_delay == BASE_RETRY_SECONDS
    assert recorder.views == [raw_json]


def test_presentation_only_events_do_not_rewrite_cache(
    quota_daemon: QuotaDaemon, monkeypatch: pytest.MonkeyPatch
) -> None:
    writes: list[AllQuotas] = []
    original_write = quota_daemon.cache.write

    def record_write(quotas: AllQuotas) -> None:
        writes.append(quotas)
        original_write(quotas)

    monkeypatch.setattr(quota_daemon.cache, "write", record_write)
    payload = view_payload()
    assert quota_daemon.accept_event(ServerSentEvent(event="view", data=json.dumps(payload)))
    providers = cast(list[dict[str, object]], payload["providers"])
    providers[0]["summary_tint"] = "warn"
    assert quota_daemon.accept_event(ServerSentEvent(event="view", data=json.dumps(payload)))
    assert len(writes) == 1
    assert json.loads(quota_daemon.view_json)["providers"][0]["summary_tint"] == "warn"


def test_malformed_view_event_is_rejected_without_cache_write(quota_daemon: QuotaDaemon) -> None:
    with pytest.raises(SSEProtocolError):
        quota_daemon.accept_event(ServerSentEvent(event="view", data='{"providers": "invalid"}'))
    assert quota_daemon.cache.read() is None
    assert quota_daemon.view_json == ""


async def test_stream_reconnects_and_keeps_latest_cache(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr("aiquota.desktop.BASE_RETRY_SECONDS", 0.01)
    install_network_monitor(monkeypatch)
    cache = QuotaCache(tmp_path / "quotas.json")
    attempts = 0
    daemon: QuotaDaemon

    async def respond(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        assert request.url.path == "/v1/events"
        assert request.headers["accept"] == "text/event-stream"
        assert request.headers["authorization"] == "Bearer test-token"
        if attempts > 1:
            daemon.stop_event.set()
            return httpx.Response(200, headers={"content-type": "text/event-stream"}, stream=OneChunkStream(b""))
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, stream=OneChunkStream(sse_view()))

    http = httpx.AsyncClient(transport=httpx.MockTransport(respond))
    daemon = QuotaDaemon(
        Config(remote_api=RemoteAPISettings(url="https://example.test", bearer_token=SecretStr("test-token"))),
        cache=cache,
        http=http,
    )
    recorder = ViewSignals(daemon.bus_interface)
    task = asyncio.create_task(daemon.stream_forever())
    try:
        await asyncio.wait_for(task, timeout=1)
        assert attempts == 2
        statuses = [change for change in recorder.properties if "Status" in change]
        assert statuses[-2:] == [
            {
                "Status": Variant("s", "disconnected"),
                "Error": Variant("s", "SSEProtocolError: AIQuota event stream ended"),
            },
            {"Status": Variant("s", "connecting"), "Error": Variant("s", "")},
        ]
        assert daemon.status == "connecting"
        assert daemon.error == ""
        assert cache.read() is not None
        assert json.loads(daemon.view_json) == view_payload()
        assert daemon.last_attempt_at > 0
        assert daemon.next_retry_at == 0
        assert recorder.views
    finally:
        if not task.done():
            daemon.stop_event.set()
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
        await http.aclose()


async def test_stream_cancellation_stops_backoff(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    install_network_monitor(monkeypatch)
    cache = QuotaCache(tmp_path / "quotas.json")
    request_started = asyncio.Event()

    async def fail(_request: httpx.Request) -> httpx.Response:
        request_started.set()
        raise httpx.ConnectError("offline test-token")

    http = httpx.AsyncClient(transport=httpx.MockTransport(fail))
    daemon = QuotaDaemon(
        Config(remote_api=RemoteAPISettings(url="https://example.test", bearer_token=SecretStr("test-token"))),
        cache=cache,
        http=http,
    )
    recorder = ViewSignals(daemon.bus_interface)
    retry_scheduled = asyncio.Event()
    set_next_retry = daemon._set_next_retry

    def record_retry(retry_at: float | None) -> None:
        set_next_retry(retry_at)
        if retry_at is not None:
            retry_scheduled.set()

    monkeypatch.setattr(daemon, "_set_next_retry", record_retry)
    task = asyncio.create_task(daemon.stream_forever())
    try:
        await asyncio.wait_for(request_started.wait(), timeout=1)
        await asyncio.wait_for(retry_scheduled.wait(), timeout=1)
        assert daemon.status == "disconnected"
        expected_error = "ConnectError: offline [redacted]"
        assert daemon.error == expected_error
        assert {"Status": Variant("s", "disconnected"), "Error": Variant("s", expected_error)} in recorder.properties
        assert daemon.last_attempt_at > 0
        assert daemon.next_retry_at > time.time()
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        assert daemon.next_retry_at == 0
    finally:
        if not task.done():
            task.cancel()
        await http.aclose()


async def test_network_recovery_wakes_backoff_and_cancels_stuck_stream_without_overlap(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("aiquota.desktop.BASE_RETRY_SECONDS", 60)
    online_callbacks = install_network_monitor(monkeypatch)
    daemon = QuotaDaemon(
        Config(remote_api=RemoteAPISettings(url="https://example.test", bearer_token=SecretStr("test-token"))),
        cache=QuotaCache(tmp_path / "quotas.json"),
    )
    recorder = ViewSignals(daemon.bus_interface)
    first_attempt_failed = asyncio.Event()
    retry_scheduled = asyncio.Event()
    backoff_woken = asyncio.Event()
    recovery_started = asyncio.Event()
    never = asyncio.Event()
    attempts = 0
    active_connections = 0
    max_active_connections = 0

    async def connect_once() -> None:
        nonlocal attempts, active_connections, max_active_connections
        attempts += 1
        active_connections += 1
        max_active_connections = max(max_active_connections, active_connections)
        try:
            if attempts == 1:
                first_attempt_failed.set()
                raise httpx.ConnectError("offline")
            if attempts == 2:
                backoff_woken.set()
                await never.wait()
            recovery_started.set()
            await never.wait()
        finally:
            active_connections -= 1

    monkeypatch.setattr(daemon, "connect_once", connect_once)
    set_next_retry = daemon._set_next_retry

    def record_retry(retry_at: float | None) -> None:
        set_next_retry(retry_at)
        if retry_at is not None:
            retry_scheduled.set()

    monkeypatch.setattr(daemon, "_set_next_retry", record_retry)
    task = asyncio.create_task(daemon.stream_forever())
    try:
        await asyncio.wait_for(first_attempt_failed.wait(), timeout=1)
        await asyncio.wait_for(retry_scheduled.wait(), timeout=1)
        assert daemon.status == "disconnected"
        assert daemon.next_retry_at > time.time()
        assert daemon.last_attempt_at > 0

        online_callbacks[0]()
        await asyncio.wait_for(backoff_woken.wait(), timeout=1)
        assert daemon.next_retry_at == 0
        assert active_connections == 1

        online_callbacks[0]()
        await asyncio.wait_for(recovery_started.wait(), timeout=1)
        assert attempts == 3
        assert max_active_connections == 1
        assert active_connections == 1

        # A shutdown racing a recovery signal cancels the in-flight request once
        # and cannot start a fourth connection.
        online_callbacks[0]()
        daemon.stop_event.set()
        await asyncio.wait_for(task, timeout=1)
        assert attempts == 3
        assert active_connections == 0
        assert daemon.next_retry_at == 0
        assert any("LastAttemptAt" in update for update in recorder.properties)
        assert any("NextRetryAt" in update for update in recorder.properties)
    finally:
        if not task.done():
            daemon.stop_event.set()
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
        await daemon.http.aclose()


async def test_invalid_event_stream_authorization_header_is_redacted(tmp_path: Path) -> None:
    with listen_tcp() as listener:
        config = Config(
            remote_api=RemoteAPISettings(
                url=f"http://{listener.host}:{listener.port}", bearer_token=SecretStr("synthetic-token\\segment\n")
            )
        )
        async with httpx.AsyncClient(trust_env=False) as http:
            daemon = QuotaDaemon(config, cache=QuotaCache(tmp_path / "quotas.json"), http=http)
            with pytest.raises(httpx.LocalProtocolError, match="Check the remote API URL and bearer token") as error:
                await daemon.connect_once()

    assert error.value.__cause__ is None
    assert error.value.__context__ is None
    assert "synthetic-token" not in "".join(traceback.format_exception(error.value))


def test_error_text_redacts_token_before_applying_bound() -> None:
    token = "secret-token"
    assert _bounded_error(RuntimeError(f"prefix {token}\nsuffix"), token) == "RuntimeError: prefix [redacted] suffix"
    assert _bounded_error(httpx.ReadTimeout(""), token) == "ReadTimeout"
    long_message = _bounded_error(RuntimeError(f"{'x' * 380}{token}{'x' * 100}"), token)
    assert long_message == f"RuntimeError: {'x' * 380}[redacted]{'x' * 100}"[:400]


if __name__ == "__main__":
    pytest_bazel.main()
