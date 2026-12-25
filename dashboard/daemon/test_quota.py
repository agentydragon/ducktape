import asyncio
import json
import time
from collections.abc import AsyncIterator
from datetime import UTC, datetime
from pathlib import Path
from typing import cast

import httpx
import pytest
import pytest_bazel
import respx
from python.runfiles import Runfiles

from dashboard.aiquota.models import AllQuotas
from dashboard.cache.quota import QuotaCache
from dashboard.daemon.main import API_URL, DashboardDaemon, QuotaStream, _bounded_error
from gnome.testing.view_daemon import ViewSignals, assert_daemon_interface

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


@pytest.fixture
async def quota_daemon(tmp_path: Path) -> AsyncIterator[QuotaStream]:
    daemon = DashboardDaemon(
        ephemeral_credentials=True,
        quota_cache=QuotaCache(tmp_path / "quotas.json"),
        view_cache_path=tmp_path / "spending.json",
    )
    try:
        yield daemon.quota
    finally:
        await daemon.close()


def test_packaged_extension_matches_daemon(quota_daemon: QuotaStream, runfiles: Runfiles) -> None:
    assert_daemon_interface(quota_daemon.bus_interface, runfiles.root())


@pytest.mark.parametrize("damaged", ["quota", "spend"])
async def test_corrupt_cache_does_not_hide_other_section(quota_daemon: QuotaStream, damaged: str) -> None:
    daemon = quota_daemon.dashboard
    quota_daemon.accept_event(json.dumps(view_payload()))
    spend = {"generated_at": NOW.isoformat(), "cards": [], "spending": {"status": "unconfigured"}}
    daemon.spend.accept_event(json.dumps(spend))
    path = quota_daemon.cache.path if damaged == "quota" else daemon.spend.view_cache_path
    path.write_text("{invalid")
    restarted = DashboardDaemon(
        ephemeral_credentials=True, quota_cache=quota_daemon.cache, view_cache_path=daemon.spend.view_cache_path
    )
    try:
        if damaged == "quota":
            assert not restarted.quota.view_json
            assert restarted.spend.view == spend
            assert restarted.spend.state().freshness == "cached"
        else:
            assert restarted.spend.view["generated_at"] is None
            assert json.loads(restarted.quota.view_json)["providers"][0]["provider"] == "codex"
            assert restarted.quota.state().freshness == "cached"
        assert path.read_text() == "{invalid"
    finally:
        await restarted.close()


def test_view_event_updates_dbus_and_raw_offline_cache(quota_daemon: QuotaStream) -> None:
    recorder = ViewSignals(quota_daemon.bus_interface)
    payload = view_payload()
    raw_json = json.dumps(payload, separators=(",", ":"))
    quota_daemon.accept_event(raw_json)

    assert json.loads(quota_daemon.view_json) == payload
    assert quota_daemon.status == "live"
    assert quota_daemon.last_attempt_at == 0
    assert quota_daemon.next_retry_at == 0
    cached = quota_daemon.cache.read()
    assert cached is not None
    assert cached.quotas.providers[0].provider == "codex"
    assert quota_daemon._retry_delay == 2.0
    assert recorder.views == [raw_json]


def test_presentation_only_events_do_not_rewrite_cache(
    quota_daemon: QuotaStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    writes: list[AllQuotas] = []
    original_write = quota_daemon.cache.write

    def record_write(quotas: AllQuotas, *, received_at: float) -> None:
        writes.append(quotas)
        original_write(quotas, received_at=received_at)

    monkeypatch.setattr(quota_daemon.cache, "write", record_write)
    payload = view_payload()
    quota_daemon.accept_event(json.dumps(payload))
    providers = cast(list[dict[str, object]], payload["providers"])
    providers[0]["summary_tint"] = "warn"
    quota_daemon.accept_event(json.dumps(payload))
    assert len(writes) == 1
    assert json.loads(quota_daemon.view_json)["providers"][0]["summary_tint"] == "warn"


@pytest.mark.parametrize("discovery_failed", [False, True])
async def test_failed_cold_poll_retains_only_matching_readings(
    quota_daemon: QuotaStream, discovery_failed: bool
) -> None:
    payload = view_payload()
    good = cast(list[dict[str, object]], payload["providers"])[0]
    good["account_id"] = "A"
    quota_daemon.accept_event(json.dumps(payload))
    initial = quota_daemon.state()
    assert initial.observed_at == NOW.timestamp()
    assert initial.received_at > 0
    failure = {"fetched_at": "2026-10-18T13:00:00Z", "result": {"kind": "error", "error": "failed"}}
    failed = {
        **good,
        "account_id": None if discovery_failed else "A",
        "last_success": None,
        "last_output": failure,
        "display": {"source": "none", "observed_at": None, "result": None},
    }
    incoming = {"fetched_at": failure["fetched_at"], "providers": [failed, {**failed, "account_id": "B"}]}
    quota_daemon.accept_event(json.dumps(incoming))
    retained = quota_daemon.state()
    assert retained.observed_at == initial.observed_at
    assert retained.generated_at == initial.generated_at + 3600
    assert retained.received_at >= initial.received_at
    quota_daemon.accept_event(json.dumps(incoming))
    assert quota_daemon.state().received_at == retained.received_at
    restarted = DashboardDaemon(
        ephemeral_credentials=True,
        quota_cache=quota_daemon.cache,
        view_cache_path=quota_daemon.dashboard.spend.view_cache_path,
    )
    try:
        for stream in (quota_daemon, restarted.quota):
            providers = {p["account_id"]: p for p in json.loads(stream.view_json)["providers"]}
            assert providers["A"]["display"]["source"] == "last_success"
            assert providers["A"]["display_windows"][0]["used"] == 42
            assert providers["A"]["last_output"]["result"]["error"] == "failed"
            assert providers["B"]["display"]["source"] == "none"
            assert stream.state().observed_at == retained.observed_at
            assert stream.state().generated_at == retained.generated_at
            assert stream.state().received_at == retained.received_at
        # A successful discovery is authoritative about removed accounts.
        restarted.quota.accept_event(json.dumps({**payload, "providers": [{**good, "account_id": "B"}]}))
        assert [p["account_id"] for p in json.loads(restarted.quota.view_json)["providers"]] == ["B"]
    finally:
        await restarted.close()


async def test_first_health_can_report_outage_after_both_views(quota_daemon: QuotaStream) -> None:
    daemon = quota_daemon.dashboard
    daemon.spend.accept_event(
        json.dumps({"generated_at": NOW.isoformat(), "cards": [], "spending": {"status": "unconfigured"}})
    )
    daemon.spend.accept_health(
        json.dumps({"source": "spend", "status": "healthy", "observed_at": None, "freshness": "unknown", "detail": ""})
    )
    quota_daemon.accept_event(json.dumps(view_payload()))
    assert quota_daemon.state().loading
    task = asyncio.create_task(daemon.wait_for_load())
    await asyncio.sleep(0)
    assert not task.done()
    quota_daemon.accept_health(
        json.dumps(
            {
                "source": "quota",
                "status": "unavailable",
                "observed_at": None,
                "freshness": "unknown",
                "detail": "Provider outage",
            }
        )
    )
    async with asyncio.timeout(2):
        result = await task
    assert result.spend.loaded
    assert not result.quota.loaded
    assert result.quota.source_health == "unavailable"


def test_malformed_view_event_is_rejected_without_cache_write(quota_daemon: QuotaStream) -> None:
    with pytest.raises(RuntimeError, match="invalid quota event"):
        quota_daemon.accept_event('{"providers": "invalid"}')
    assert quota_daemon.cache.read() is None
    assert quota_daemon.view_json == ""


async def test_login_replaces_both_ready_views_from_the_new_session(
    quota_daemon: QuotaStream, monkeypatch: pytest.MonkeyPatch
) -> None:
    daemon = quota_daemon.dashboard
    daemon.quota._set_status("live", "")
    daemon.spend._set_status("live", "")

    async def authorize() -> None:
        daemon.auth.access_token = "new-session"
        daemon.auth.access_token_expires_at = time.monotonic() + 120

    monkeypatch.setattr(daemon.auth, "login", authorize)
    spend_loaded = asyncio.Event()
    send_health = asyncio.Event()
    send_quota = asyncio.Event()
    quota_loaded = asyncio.Event()
    spending: dict[str, object] = {"generated_at": NOW.isoformat(), "cards": [], "spending": {"status": "unconfigured"}}

    async def events(request: httpx.Request) -> httpx.Response:
        assert request.headers["authorization"] == "Bearer new-session"

        async def chunks() -> AsyncIterator[bytes]:
            if request.url.path == daemon.spend.endpoint:
                yield sse_view(spending)
                spend_loaded.set()
                await send_health.wait()
                yield b'event: health\ndata: {"source":"spend","status":"healthy","observed_at":null,"freshness":"unknown","detail":""}\n\n'
            else:
                yield b'event: health\ndata: {"source":"quota","status":"unavailable","waiting":true,"observed_at":null,"freshness":"unknown","detail":"Waiting"}\n\n'
                await send_quota.wait()
                yield sse_view()
                yield b'event: health\ndata: {"source":"quota","status":"degraded","observed_at":null,"freshness":"stale","detail":"Partial quota data"}\n\n'
                quota_loaded.set()
            await asyncio.Future()

        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=chunks())

    async with asyncio.timeout(4), respx.mock(base_url=API_URL) as api:
        api.get(daemon.quota.endpoint).mock(side_effect=events)
        api.get(daemon.spend.endpoint).mock(side_effect=events)
        daemon.start_login()
        daemon.quota.accept_event(json.dumps(view_payload()))
        assert daemon.quota.cache.read() is None
        assert daemon.status().authentication == "authorizing"
        assert daemon.spend.state().status == "authorizing"
        waiting = asyncio.create_task(daemon.wait_for_load())
        await spend_loaded.wait()
        assert not waiting.done()
        assert daemon.spend.view == spending
        assert daemon.spend.status == "live"
        assert daemon.quota.state().loading
        send_quota.set()
        await quota_loaded.wait()
        assert daemon.spend.state().loading
        assert not daemon.spend.state().loaded
        assert not waiting.done()
        send_health.set()
        loaded = await waiting
        assert loaded.quota.source_health == "degraded"
        assert loaded.quota.loaded
        assert loaded.spend.loaded
        assert loaded.authentication == "signed-in"
        assert daemon.quota.status == "live"
        assert daemon.quota.cache.read() is not None


async def test_two_streams_one_session_and_independent_recovery(quota_daemon: QuotaStream) -> None:
    daemon = quota_daemon.dashboard
    daemon.auth.access_token = "shared-token"
    daemon.auth.access_token_expires_at = time.monotonic() + 120
    quota_received = asyncio.Event()
    retrying = asyncio.Event()

    async def quota_response(request: httpx.Request) -> httpx.Response:
        assert request.headers["authorization"] == "Bearer shared-token"

        async def chunks() -> AsyncIterator[bytes]:
            yield sse_view()
            quota_received.set()
            await asyncio.Future()

        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=chunks())

    async def retry(delay: float) -> bool:
        retrying.set()
        await asyncio.Future()
        return False

    with respx.mock(base_url=API_URL) as api:
        quota = api.get("/api/quota/v1/events").mock(side_effect=quota_response)
        spend = api.get("/api/spend/v2/events").respond(503)
        with pytest.MonkeyPatch.context() as patches:
            patches.setattr(daemon.spend, "_wait_for_retry_or_network", retry)
            daemon.start_streams()
            async with asyncio.timeout(4):
                await asyncio.gather(quota_received.wait(), retrying.wait())
            assert spend.calls.last.request.headers["authorization"] == "Bearer shared-token"
            assert quota.call_count == spend.call_count == 1
            assert daemon.quota.status == "live"
            assert daemon.spend.status == "offline"
            assert daemon.spend.next_retry_at > 0
            assert daemon.quota.cache.read() is not None
            await daemon.close()
            assert not daemon.spend.next_retry_at
            assert daemon.spend.stream_task is daemon.quota.stream_task is None


def test_redact_token_before_truncation() -> None:
    assert "shared-token" not in _bounded_error(ValueError("shared-token"), "shared-token")
    assert "Bearer" not in _bounded_error(httpx.LocalProtocolError("Bearer secret"), None)


if __name__ == "__main__":
    pytest_bazel.main()
