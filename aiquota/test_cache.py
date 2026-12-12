import json
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
import pytest
import pytest_bazel

from aiquota.cache import QuotaCache
from aiquota.models import (
    AllQuotas,
    ExtraSpend,
    FetchError,
    FetchSuccess,
    ProviderFetch,
    ProviderQuota,
    QuotaWindow,
    SuccessfulProviderFetch,
)
from aiquota.providers.base import Provider
from aiquota.render.view_model import AllQuotasView, DisplaySelection, to_view

if __name__ == "__main__":
    pytest_bazel.main()


@dataclass
class _Provider(Provider):
    name: str
    output: ProviderFetch
    fetch_count: int = 0

    async def fetch(self) -> ProviderFetch:
        self.fetch_count += 1
        return self.output


@pytest.mark.parametrize("lookup_failed", [False, True])
async def test_cache_retains_banked_resets_without_windows(tmp_path: Path, lookup_failed: bool) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json")
    now = datetime.now(UTC)
    result = FetchSuccess(available_reset_credits=2, reset_credit_expiry_lookup_failed=lookup_failed)
    output = ProviderFetch(fetched_at=now, result=result)
    await cache.fetch_all([_Provider("codex", output)])

    restored = cache.read()
    assert restored is not None
    (provider,) = restored.providers
    assert provider.last_output == output
    assert provider.last_success == SuccessfulProviderFetch(fetched_at=now, result=result)


def test_cache_reads_reset_credit_snapshot_without_new_failure_flag(tmp_path: Path) -> None:
    now = datetime.now(UTC).isoformat()
    path = tmp_path / "legacy-cache.json"
    path.write_text(
        json.dumps(
            {
                "providers": [
                    {
                        "provider": "codex",
                        "last_output": {"fetched_at": now, "result": {"kind": "success", "available_reset_credits": 2}},
                        "last_success": {
                            "fetched_at": now,
                            "result": {"kind": "success", "available_reset_credits": 2},
                        },
                    }
                ],
                "fetched_at": now,
            }
        )
    )

    restored = QuotaCache(path=path).read()

    assert restored is not None
    provider = restored.providers[0]
    assert isinstance(provider.last_output.result, FetchSuccess)
    assert provider.last_output.result.available_reset_credits == 2
    assert provider.last_output.result.reset_credit_expiry_lookup_failed is False
    assert provider.last_success is not None
    assert provider.last_success.result.available_reset_credits == 2
    assert provider.last_success.result.reset_credit_expiry_lookup_failed is False


def test_cache_missing_returns_none(tmp_path: Path) -> None:
    cache = QuotaCache(path=tmp_path / "nonexistent.json")
    assert cache.read() is None


def test_cache_corrupt_returns_none(tmp_path: Path) -> None:
    path = tmp_path / "bad.json"
    path.write_text("not json")
    cache = QuotaCache(path=path)
    assert cache.read() is None


async def test_inventory_error_retains_only_matching_provider_accounts(tmp_path: Path) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json", ttl=timedelta(0))
    observed = datetime.now(UTC) - timedelta(hours=1)
    output = _success(observed, QuotaWindow(used_percent=42, reset_seconds=3600, window_seconds=18000))
    claude = _Provider("claude", output)
    claude.account_id = "account-a"
    claude.account_label = "A"
    codex = _Provider("codex", output)
    codex.account_id = "account-a"
    previous = await cache.fetch_all([claude, codex])

    failure = _error(datetime.now(UTC), "CLIProxyAPI inventory unavailable")
    result = await cache.fetch_all([_Provider("claude", failure)])

    assert [(q.provider, q.account_id, q.account_label) for q in result.providers] == [
        ("claude", None, None),
        ("claude", "account-a", "A"),
    ]
    unknown, retained = result.providers
    assert unknown.last_success is None
    assert retained.last_output == failure
    assert retained.last_success is not None
    assert retained.last_success == previous.providers[0].last_success
    assert cache.read() == result


async def test_force_refresh_bypasses_fresh_cache(tmp_path: Path) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json")
    provider = _Provider("test", _success(datetime.now(UTC)))

    await cache.fetch_all([provider])
    await cache.fetch_all([provider])
    await cache.fetch_all([provider], force_refresh=True)

    assert provider.fetch_count == 2


async def test_remote_refresh_falls_back_to_stale_local_snapshot(tmp_path: Path) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json")
    cached = AllQuotas(providers=[], fetched_at=datetime.now(UTC) - timedelta(hours=1))
    cache.write(cached)

    async def unavailable() -> AllQuotasView:
        raise OSError("offline")

    view = await cache.fetch_remote_view(unavailable, force_refresh=True)
    assert view.connection_error == "OSError: offline"
    assert view.fetched_at == cached.fetched_at


@pytest.mark.parametrize(
    ("error", "expected"),
    [
        (httpx.ReadTimeout(""), "ReadTimeout"),
        (httpx.ConnectError("DNS lookup failed"), "ConnectError: DNS lookup failed"),
        (httpx.InvalidURL("bad URL"), "InvalidURL: bad URL"),
    ],
)
async def test_remote_error_preserves_exception_type_and_message(
    tmp_path: Path, error: Exception, expected: str
) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json")
    cached = AllQuotas(providers=[], fetched_at=datetime.now(UTC))
    cache.write(cached)

    async def unavailable() -> AllQuotasView:
        raise error

    view = await cache.fetch_remote_view(unavailable, force_refresh=True)
    assert view.connection_error == expected
    assert view.fetched_at == cached.fetched_at


def _success(now: datetime, window: QuotaWindow | None = None) -> ProviderFetch:
    return ProviderFetch(fetched_at=now, result=FetchSuccess(windows=[window] if window else []))


def _error(now: datetime, msg: str) -> ProviderFetch:
    return ProviderFetch(fetched_at=now, result=FetchError(error=msg))


async def test_disk_cache_keeps_last_reading_across_empty_results_and_errors(tmp_path: Path) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json", ttl=timedelta(0))
    now = datetime.now(UTC) - timedelta(minutes=1)
    provider = _Provider("codex", _error(now, "HTTP 503"))
    await cache.fetch_all([provider])
    initial = cache.read()
    assert initial is not None
    assert initial.providers[0].last_output == provider.output
    assert initial.providers[0].last_success is None

    observed = now + timedelta(seconds=1)
    window = QuotaWindow(used_percent=72, reset_seconds=86400, window_seconds=604800)
    provider.output = _success(observed, window)
    fresh = await cache.fetch_all([provider])
    expected = SuccessfulProviderFetch(fetched_at=observed, result=FetchSuccess(windows=[window]))
    assert fresh.providers[0].last_output == provider.output
    assert fresh.providers[0].last_success == expected

    # Fresh Codex accounts can return an empty success. Neither that nor a
    # subsequent outage should erase or re-date the last substantive reading.
    for output in (_success(now + timedelta(seconds=2)), _error(now + timedelta(seconds=3), "HTTP 504")):
        provider.output = output
        refreshed = await cache.fetch_all([provider])
        assert refreshed.providers[0].last_output == output
        assert refreshed.providers[0].last_success == expected
        assert cache.read() == refreshed


async def test_spend_only_observation_replaces_old_windows_without_relabeling_them_fresh(tmp_path: Path) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json", ttl=timedelta(0))
    observed = datetime(2026, 1, 15, 12, tzinfo=UTC)
    window = QuotaWindow(used_percent=60, reset_seconds=3600, window_seconds=18000)
    provider = _Provider("claude", _success(observed - timedelta(minutes=5), window))
    await cache.fetch_all([provider])

    spend = ExtraSpend(is_enabled=False, monthly_limit_usd=100, used_usd=25.5, utilization=25.5)
    provider.output = ProviderFetch(fetched_at=observed, result=FetchSuccess(extra_spend=spend))
    fresh = to_view(await cache.fetch_all([provider]), observed).providers[0]
    assert fresh.monthly_extra_spend == spend
    assert fresh.display.observed_at == observed
    assert fresh.display_windows == []

    failed_at = observed + timedelta(minutes=1)
    provider.output = _error(failed_at, "offline")
    fallback = to_view(await cache.fetch_all([provider]), failed_at).providers[0]
    assert fallback.monthly_extra_spend == spend
    assert fallback.display.observed_at == observed
    assert fallback.stale_since is None
    assert fallback.error_summary == "Refresh failed"
    assert fallback.display_windows == []


async def test_remote_view_cache_preserves_server_selection(tmp_path: Path) -> None:
    now = datetime.now(UTC)
    fetch = _success(now, QuotaWindow(used_percent=10, reset_seconds=3600, window_seconds=18000))
    view = to_view(AllQuotas(providers=[ProviderQuota(provider="test", last_output=fetch)], fetched_at=now), now)
    # A server selection must survive caching even if local selection policy changes.
    view.providers[0].display = DisplaySelection(source="none", observed_at=None, result=None)
    cache = QuotaCache(path=tmp_path / "cache.json")

    async def fetch_view() -> AllQuotasView:
        return view

    fetched = await cache.fetch_remote_view(fetch_view, force_refresh=True)
    assert fetched.providers[0].display == view.providers[0].display

    async def unavailable() -> AllQuotasView:
        raise OSError("offline")

    offline = await cache.fetch_remote_view(unavailable, force_refresh=True)
    assert offline.connection_error == "OSError: offline"
    assert offline.providers[0].display == view.providers[0].display
    assert offline.providers[0].display_windows == []
    assert cache.read() is not None  # the desktop's raw-cache reader remains compatible


async def test_cached_view_recomputes_deadlines_without_rewriting_observations(tmp_path: Path) -> None:
    now = datetime.now(UTC)
    observed = now - timedelta(seconds=90)
    cache = QuotaCache(path=tmp_path / "cache.json")
    window = QuotaWindow(
        used_percent=100, reset_seconds=60, window_seconds=18000, reset_at=observed + timedelta(seconds=60)
    )
    fetch = _success(observed, window)
    view = to_view(
        AllQuotas(providers=[ProviderQuota(provider="codex", last_output=fetch)], fetched_at=observed), observed
    )
    original = view.model_dump_json()
    cache.path.write_text(original)

    async def unexpected_fetch() -> AllQuotasView:
        raise AssertionError("fresh cache must not contact server")

    refreshed = await cache.fetch_remote_view(unexpected_fetch)
    assert refreshed.providers[0].display_windows[0].reset_pending
    assert refreshed.providers[0].display.result == view.providers[0].display.result
    assert cache.path.read_text() == original
