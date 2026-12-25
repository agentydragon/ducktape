"""Tests for the desktop daemon's event-stream projection."""

from __future__ import annotations

import asyncio
import json
import time
from collections.abc import AsyncIterator, Iterator, Mapping
from pathlib import Path
from unittest.mock import AsyncMock, call

import httpx
import pytest
import pytest_bazel
import respx
from dbus_fast import Variant
from httpx_sse import SSEError
from python.runfiles import Runfiles

from dashboard.daemon import main
from dashboard.daemon.credentials import EphemeralTokenStore, SecretServiceTokenStore
from dashboard.daemon.main import DashboardDaemon, SpendStream
from dashboard.daemon.oauth import AuthenticationRequiredError
from finance.plaid.spend.testing import dashboard
from gnome.testing.view_daemon import ViewSignals, assert_daemon_interface


@pytest.fixture
async def daemon(tmp_path: Path) -> AsyncIterator[SpendStream]:
    instance = DashboardDaemon(view_cache_path=tmp_path / "view.json")
    try:
        yield instance.spend
    finally:
        await instance.close()


@pytest.fixture
def api(daemon: SpendStream) -> Iterator[respx.Router]:
    daemon.auth.access_token = "test-token"
    daemon.auth.access_token_expires_at = time.monotonic() + 3600
    with respx.mock(base_url=main.API_URL) as router:
        yield router


def _event(view: Mapping[str, object]) -> str:
    return f"event: view\ndata: {json.dumps(view, ensure_ascii=False)}\n\n"


async def test_ephemeral_credentials_are_session_local() -> None:
    daemon = DashboardDaemon(ephemeral_credentials=True)
    other_daemon = DashboardDaemon(ephemeral_credentials=True)
    default_daemon = DashboardDaemon()
    try:
        assert isinstance(daemon.token_store, EphemeralTokenStore)
        assert type(default_daemon.token_store) is SecretServiceTokenStore
        assert await daemon.token_store.load_refresh_token() is None
        await daemon.token_store.save_refresh_token("first")
        await daemon.token_store.save_refresh_token("rotated")
        assert await daemon.token_store.load_refresh_token() == "rotated"
        assert await other_daemon.token_store.load_refresh_token() is None
        await daemon.token_store.clear()
        assert await daemon.token_store.load_refresh_token() is None
    finally:
        await daemon.close()
        await other_daemon.close()
        await default_daemon.close()


def test_packaged_extension_matches_daemon(daemon: SpendStream, runfiles: Runfiles) -> None:
    assert_daemon_interface(daemon.bus_interface, runfiles.root())
    assert_daemon_interface(daemon.dashboard.session, runfiles.root())


async def test_stream_views_are_emitted_through_the_dbus_interface(daemon: SpendStream, api: respx.Router) -> None:
    first = {"generated_at": "2026-10-18T12:00:00Z", "cards": [], "spending": {"status": "unconfigured"}}
    second = dashboard.spend_view().model_dump(mode="json")
    second["cards"][0]["label"] = "Updated\u2028card"
    events = api.get("/api/spend/v2/events").respond(
        headers={"content-type": "text/event-stream; charset=utf-8"},
        text=_event(first) + ": keepalive\n\nevent: ignored\ndata: unknown\n\n" + _event(second),
    )
    daemon._retry_delay = 60.0
    recorder = ViewSignals(daemon.bus_interface)
    assert await daemon._consume_events() is False

    assert events.call_count == 1
    assert events.calls.last.request.headers["authorization"] == "Bearer test-token"
    assert events.calls.last.request.headers["accept"] == "text/event-stream"
    assert [json.loads(view) for view in recorder.views] == [first, second]
    assert recorder.properties[0]["Status"] == Variant("s", "live")
    assert recorder.properties[-1]["ObservedAt"].value == daemon.observed_at
    assert daemon.view == second
    assert daemon._retry_delay == 2.0


async def test_successful_html_response_is_not_a_view_stream(daemon: SpendStream, api: respx.Router) -> None:
    api.get("/api/spend/v2/events").respond(headers={"content-type": "text/html"}, text="<html>Sign in</html>")
    with pytest.raises(SSEError, match="text/event-stream"):
        await daemon._consume_events()


async def test_invalid_update_keeps_last_valid_view(daemon: SpendStream, api: respx.Router) -> None:
    view = {"generated_at": "2026-10-18T12:00:00Z", "cards": [], "spending": {"status": "unconfigured"}}
    api.get("/api/spend/v2/events").respond(
        headers={"content-type": "text/event-stream"},
        text=f"data: {json.dumps(view)}\n\n" + _event({**view, "spending": {"status": "complete"}}),
    )
    with pytest.raises(RuntimeError, match="invalid view"):
        await daemon._consume_events()
    assert daemon.view == view


async def test_unauthorized_event_stream_forces_token_refresh(
    daemon: SpendStream, api: respx.Router, monkeypatch: pytest.MonkeyPatch
) -> None:
    token = AsyncMock(return_value="test-token")
    monkeypatch.setattr(daemon.auth, "access_token_for_api", token)
    api.get("/api/spend/v2/events").respond(401)
    assert await daemon._consume_events() is True
    assert token.await_args_list == [call(), call(rejected_token="test-token")]


async def test_repeated_unauthorized_event_stream_is_an_error_not_an_immediate_retry(
    daemon: SpendStream, api: respx.Router, monkeypatch: pytest.MonkeyPatch
) -> None:
    token = AsyncMock(return_value="test-token")
    monkeypatch.setattr(daemon.auth, "access_token_for_api", token)
    api.get("/api/spend/v2/events").respond(401)
    assert await daemon._consume_events() is True
    with pytest.raises(RuntimeError, match="rejected"):
        await daemon._consume_events()
    assert await daemon._consume_events() is True
    assert token.await_args_list == [
        call(),
        call(rejected_token="test-token"),
        call(),
        call(),
        call(rejected_token="test-token"),
    ]


async def test_keepalives_do_not_extend_token_lifetime(
    daemon: SpendStream, api: respx.Router, monkeypatch: pytest.MonkeyPatch
) -> None:
    async def keepalives() -> AsyncIterator[bytes]:
        while True:
            yield b": keepalive\n\n"
            await asyncio.sleep(0.05)

    monkeypatch.setattr(daemon.auth, "access_token_for_api", AsyncMock(return_value="short-lived"))
    daemon.auth.access_token_expires_at = time.monotonic() + 31
    api.get("/api/spend/v2/events").mock(
        return_value=httpx.Response(200, headers={"content-type": "text/event-stream"}, content=keepalives())
    )
    async with asyncio.timeout(4):
        assert await daemon._consume_events() is True


async def test_view_survives_daemon_restart_and_is_marked_cached(tmp_path: Path) -> None:
    view = dashboard.spend_view().model_dump(mode="json")
    path = tmp_path / "view.json"
    daemon = DashboardDaemon(view_cache_path=path).spend
    try:
        daemon._set_view(view)
        daemon._set_status("offline", "HTTP 503")
    finally:
        await daemon.dashboard.close()

    restarted = DashboardDaemon(view_cache_path=path).spend
    try:
        assert restarted.view == view
        assert restarted.status == "offline"
        assert restarted.error == "HTTP 503"
    finally:
        await restarted.dashboard.close()


async def test_pace_history_survives_refresh_failure_and_restart_until_replaced(
    daemon: SpendStream, api: respx.Router
) -> None:
    daemon.accept_event(dashboard.spend_view().model_dump_json())
    daemon.accept_health(
        json.dumps({"source": "spend", "status": "healthy", "observed_at": None, "freshness": "current", "detail": ""})
    )
    payload: dict[str, object] = {
        "generated_at": "2026-10-18T12:01:00Z",
        "time_zone": "UTC",
        "currency": "USD",
        "status": "active",
        "last_synced_at": None,
        "daily_reference_minor_units": 1000,
        "windows": [
            {
                "period_id": "rolling_7d",
                "points": [{"date": "2026-10-18", "observed_daily_minor_units": 250, "coverage_complete": True}],
            }
        ],
        "issues": [],
        "categories": {},
        "daily": [],
    }
    history = api.get("/api/spend/v1/pace-history").respond(json=payload)
    assert json.loads(await daemon.get_pace_history()) == payload
    assert history.call_count == 1
    assert history.calls.last.request.headers["authorization"] == "Bearer test-token"

    history.respond(503)
    assert json.loads(await daemon.get_pace_history()) == {**payload, "cached": True}
    history.respond(json={"status": "active", "windows": []})
    assert json.loads(await daemon.get_pace_history()) == {**payload, "cached": True}
    daemon._set_status("offline", "disconnected")
    assert json.loads(await daemon.get_pace_history()) == {**payload, "cached": True}
    assert history.call_count == 3
    assert "test-token" not in daemon.view_cache_path.read_text()
    assert daemon.view_cache_path.stat().st_mode & 0o077 == 0

    restarted = DashboardDaemon(view_cache_path=daemon.view_cache_path).spend
    try:
        assert restarted.view == daemon.view
        for status in ("offline", "connecting"):
            restarted._set_status(status, "")
            assert json.loads(await restarted.get_pace_history()) == {**payload, "cached": True}
        assert history.call_count == 3
        restarted.auth.access_token = "test-token"
        restarted.auth.access_token_expires_at = time.monotonic() + 3600
        restarted.accept_event(json.dumps(daemon.view))
        restarted.accept_health(
            json.dumps(
                {"source": "spend", "status": "healthy", "observed_at": None, "freshness": "current", "detail": ""}
            )
        )
        history.respond(json={**payload, "daily_reference_minor_units": 2000})
        assert json.loads(await restarted.get_pace_history()) == {**payload, "daily_reference_minor_units": 2000}
        restarted._set_view({**daemon.view, "spending": {"status": "unconfigured"}})
        restarted._set_status("offline", "offline")
        assert json.loads(await restarted.get_pace_history()) is None
    finally:
        await restarted.dashboard.close()


async def test_token_refresh_reconnect_skips_retry_backoff(
    daemon: SpendStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    attempts = 0
    waits: list[float] = []

    async def consume_events() -> bool:
        nonlocal attempts
        attempts += 1
        if attempts == 2:
            daemon.shutting_down = True
        return attempts == 1

    async def wait_for_retry(delay: float) -> bool:
        waits.append(delay)
        raise AssertionError("token refresh should reconnect without retry backoff")

    monkeypatch.setattr(daemon, "_consume_events", consume_events)
    monkeypatch.setattr(daemon, "_wait_for_retry_or_network", wait_for_retry)
    await daemon._stream_forever()

    assert attempts == 2
    assert waits == []


async def test_retry_properties_track_attempt_schedule_and_stop(
    daemon: SpendStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    recorder = ViewSignals(daemon.bus_interface)
    monkeypatch.setattr(main.time, "time", lambda: 100.0)

    async def consume_events() -> bool:
        return False

    async def wait_for_retry(delay: float) -> bool:
        assert delay == 2.0
        assert daemon.next_retry_at == 102.0
        daemon.shutting_down = True
        return False

    monkeypatch.setattr(daemon, "_consume_events", consume_events)
    monkeypatch.setattr(daemon, "_wait_for_retry_or_network", wait_for_retry)
    await daemon._stream_forever()
    assert daemon.last_attempt_at == 100.0
    assert daemon.next_retry_at == 0.0
    assert {"LastAttemptAt": Variant("d", 100.0)} in recorder.properties
    assert [change["NextRetryAt"] for change in recorder.properties if "NextRetryAt" in change] == [
        Variant("d", 102.0),
        Variant("d", 0.0),
    ]


async def test_authentication_required_does_not_schedule_retry(
    daemon: SpendStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    recorder = ViewSignals(daemon.bus_interface)
    attempts = 0

    async def consume_events() -> bool:
        nonlocal attempts
        attempts += 1
        raise AuthenticationRequiredError("Sign in again")

    async def wait_for_retry(_delay: float) -> bool:
        raise AssertionError("authentication-required must not retry")

    monkeypatch.setattr(daemon, "_consume_events", consume_events)
    monkeypatch.setattr(daemon, "_wait_for_retry_or_network", wait_for_retry)
    await daemon._stream_forever()
    assert attempts == 1
    assert daemon.status == "authentication-required"
    assert {
        "Status": Variant("s", "authentication-required"),
        "LastError": Variant("s", "Sign in again"),
    } in recorder.properties
    assert daemon.next_retry_at == 0.0


async def test_network_recovery_cancels_stuck_stream_before_reconnecting(
    daemon: SpendStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    first_attempt_started = asyncio.Event()
    attempts = 0
    active = 0
    maximum_active = 0

    async def consume_events() -> bool:
        nonlocal attempts, active, maximum_active
        attempts += 1
        active += 1
        maximum_active = max(maximum_active, active)
        try:
            if attempts == 1:
                first_attempt_started.set()
                await asyncio.Future()
            daemon.shutting_down = True
            return False
        finally:
            active -= 1

    monkeypatch.setattr(daemon, "_consume_events", consume_events)
    daemon._ensure_stream_task()
    assert daemon.stream_task is not None
    async with asyncio.timeout(3):
        await first_attempt_started.wait()
    daemon.network_online()
    async with asyncio.timeout(3):
        await daemon.stream_task

    assert attempts == 2
    assert maximum_active == 1
    assert daemon.next_retry_at == 0.0


async def test_network_recovery_interrupts_long_retry_wait(
    daemon: SpendStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    daemon._retry_delay = 60.0
    retry_scheduled = asyncio.Event()
    attempts = 0
    original_set_next_retry_at = daemon._set_next_retry_at

    def set_next_retry_at(timestamp: float) -> None:
        original_set_next_retry_at(timestamp)
        if timestamp > 0:
            retry_scheduled.set()

    async def consume_events() -> bool:
        nonlocal attempts
        attempts += 1
        if attempts == 2:
            daemon.shutting_down = True
            return False
        raise RuntimeError("offline")

    monkeypatch.setattr(daemon, "_set_next_retry_at", set_next_retry_at)
    monkeypatch.setattr(daemon, "_consume_events", consume_events)
    daemon._ensure_stream_task()
    assert daemon.stream_task is not None
    async with asyncio.timeout(3):
        await retry_scheduled.wait()
    assert daemon.next_retry_at >= time.time() + 59
    daemon.network_online()
    async with asyncio.timeout(3):
        await daemon.stream_task

    assert attempts == 2
    assert daemon.next_retry_at == 0.0


async def test_network_recovery_during_login_does_not_restart_stream(
    daemon: SpendStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    first_attempt_started = asyncio.Event()
    login_started = asyncio.Event()
    finish_login = asyncio.Event()
    second_attempt_started = asyncio.Event()
    attempts = 0
    active = 0
    maximum_active = 0

    async def consume_events() -> bool:
        nonlocal attempts, active, maximum_active
        attempts += 1
        active += 1
        maximum_active = max(maximum_active, active)
        try:
            if attempts == 1:
                first_attempt_started.set()
                await asyncio.Future()
            if attempts == 2:
                second_attempt_started.set()
                daemon.shutting_down = True
            return False
        finally:
            active -= 1

    async def login() -> None:
        login_started.set()
        await finish_login.wait()

    monkeypatch.setattr(daemon, "_consume_events", consume_events)
    monkeypatch.setattr(daemon.auth, "login", login)
    daemon._set_status("connecting", "")
    daemon._ensure_stream_task()
    async with asyncio.timeout(3):
        await first_attempt_started.wait()
    daemon.dashboard.start_login()
    async with asyncio.timeout(3):
        await login_started.wait()
    assert active == 0
    daemon.network_online()
    assert attempts == 1
    finish_login.set()
    assert daemon.dashboard.login_task is not None
    async with asyncio.timeout(3):
        await daemon.dashboard.login_task
        await second_attempt_started.wait()
    assert daemon.stream_task is not None
    async with asyncio.timeout(3):
        await daemon.stream_task

    assert attempts == 2
    assert maximum_active == 1


async def test_source_outage_and_recovery_on_open_connection(daemon: SpendStream, api: respx.Router) -> None:
    view = dashboard.spend_view().model_dump(mode="json")
    outage = {
        "source": "spend",
        "status": "unavailable",
        "detail": "database unavailable",
        "observed_at": None,
        "freshness": "unknown",
    }
    events = api.get(daemon.endpoint).respond(
        headers={"content-type": "text/event-stream"},
        text=_event(view) + f"event: health\ndata: {json.dumps(outage)}\n\n: keepalive\n\n",
    )
    assert not await daemon._consume_events()
    assert events.called
    state = daemon.state()
    assert state.status == "live"
    assert not state.loaded
    assert state.source_health == "unavailable"
    assert state.source_detail == "database unavailable"
    assert state.freshness == "cached"
    assert state.observed_at > 0
    assert daemon.view == view
    assert await daemon.get_pace_history() == "null"
    daemon.accept_event(json.dumps(view))
    daemon.accept_health(
        json.dumps(
            {**outage, "status": "healthy", "detail": "", "observed_at": view["generated_at"], "freshness": "current"}
        )
    )
    assert daemon.state().loaded
    assert daemon.state().freshness == "current"
    observed = daemon.state().observed_at
    daemon.accept_event(json.dumps({**view, "generated_at": "2030-01-01T10:04:00Z"}))
    assert daemon.state().observed_at == observed
    assert daemon.state().generated_at != observed
    restarted = DashboardDaemon(view_cache_path=daemon.view_cache_path, ephemeral_credentials=True)
    try:
        cached = restarted.spend.state()
        assert cached.observed_at == observed
        assert cached.generated_at == daemon.state().generated_at
        assert cached.received_at == daemon.state().received_at > 0
    finally:
        await restarted.close()
    daemon._set_status("offline", "connection lost")
    assert daemon.state().source_health == "unknown"
    assert daemon.state().freshness == "cached"


async def test_corrupt_metadata_keeps_valid_spend_view_and_allows_startup(tmp_path: Path) -> None:
    path = tmp_path / "view.json"
    view = dashboard.spend_view().model_dump(mode="json")
    path.write_text(
        json.dumps(
            {
                "view": view,
                "last_attempt_at": {"bad": 1},
                "last_success_at": -100,
                "last_error_at": "not a timestamp",
                "pace_history": [False],
            }
        )
    )
    instance = DashboardDaemon(view_cache_path=path, ephemeral_credentials=True)
    try:
        assert instance.spend.view == view
        assert instance.spend.state().freshness == "cached"
        assert instance.spend.last_attempt_at == 0
        assert await instance.spend.get_pace_history() == "null"
        await instance.token_store.save_refresh_token("test")
        instance.auth.access_token = "access"
        await instance.logout()
        assert instance.auth.access_token is None
        assert await instance.token_store.load_refresh_token() is None
        assert instance.status().authentication == "authentication-required"
        assert instance.spend.view == view
        await instance.refresh()
        async with asyncio.timeout(3):
            status = await instance.wait_for_load()
        assert status.authentication == status.spend.status == status.quota.status == "authentication-required"
    finally:
        await instance.close()


if __name__ == "__main__":
    pytest_bazel.main()
