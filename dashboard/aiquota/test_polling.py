from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

import pytest_bazel

from dashboard.aiquota.models import (
    ExtraSpend,
    FetchError,
    FetchSuccess,
    ProviderFetch,
    QuotaWindow,
    SuccessfulProviderFetch,
)
from dashboard.aiquota.polling import poll_quotas
from dashboard.aiquota.providers.base import Provider
from dashboard.aiquota.render.view_model import to_view

if __name__ == "__main__":
    pytest_bazel.main()


@dataclass
class _Provider(Provider):
    name: str
    output: ProviderFetch

    async def fetch(self) -> ProviderFetch:
        return self.output


async def test_inventory_error_retains_only_matching_provider_accounts() -> None:
    observed = datetime.now(UTC) - timedelta(hours=1)
    output = _success(observed, QuotaWindow(used_percent=42, reset_seconds=3600, window_seconds=18000))
    claude = _Provider("claude", output)
    claude.account_id = "account-a"
    claude.account_label = "A"
    codex = _Provider("codex", output)
    codex.account_id = "account-a"
    previous = await poll_quotas([claude, codex], None)

    failure = _error(datetime.now(UTC), "CLIProxyAPI inventory unavailable")
    result = await poll_quotas([_Provider("claude", failure)], previous)

    assert [(q.provider, q.account_id, q.account_label) for q in result.providers] == [
        ("claude", None, None),
        ("claude", "account-a", "A"),
    ]
    unknown, retained = result.providers
    assert unknown.last_success is None
    assert retained.last_output == failure
    assert retained.last_success is not None
    assert retained.last_success == previous.providers[0].last_success


def _success(now: datetime, window: QuotaWindow | None = None) -> ProviderFetch:
    return ProviderFetch(fetched_at=now, result=FetchSuccess(windows=[window] if window else []))


def _error(now: datetime, msg: str) -> ProviderFetch:
    return ProviderFetch(fetched_at=now, result=FetchError(error=msg))


async def test_poll_keeps_last_reading_across_empty_results_and_errors() -> None:
    now = datetime.now(UTC) - timedelta(minutes=1)
    provider = _Provider("codex", _error(now, "HTTP 503"))
    initial = await poll_quotas([provider], None)
    assert initial.providers[0].last_output == provider.output
    assert initial.providers[0].last_success is None

    observed = now + timedelta(seconds=1)
    window = QuotaWindow(used_percent=72, reset_seconds=86400, window_seconds=604800)
    provider.output = _success(observed, window)
    fresh = await poll_quotas([provider], initial)
    expected = SuccessfulProviderFetch(fetched_at=observed, result=FetchSuccess(windows=[window]))
    assert fresh.providers[0].last_output == provider.output
    assert fresh.providers[0].last_success == expected

    # Fresh Codex accounts can return an empty success. Neither that nor a
    # subsequent outage should erase or re-date the last substantive reading.
    for output in (_success(now + timedelta(seconds=2)), _error(now + timedelta(seconds=3), "HTTP 504")):
        provider.output = output
        refreshed = await poll_quotas([provider], fresh)
        assert refreshed.providers[0].last_output == output
        assert refreshed.providers[0].last_success == expected
        fresh = refreshed


async def test_spend_only_observation_replaces_old_windows_without_relabeling_them_fresh() -> None:
    observed = datetime(2026, 1, 15, 12, tzinfo=UTC)
    window = QuotaWindow(used_percent=60, reset_seconds=3600, window_seconds=18000)
    provider = _Provider("claude", _success(observed - timedelta(minutes=5), window))
    previous = await poll_quotas([provider], None)

    spend = ExtraSpend(is_enabled=False, monthly_limit_usd=100, used_usd=25.5, utilization=25.5)
    provider.output = ProviderFetch(fetched_at=observed, result=FetchSuccess(extra_spend=spend))
    current = await poll_quotas([provider], previous)
    fresh = to_view(current, observed).providers[0]
    assert fresh.monthly_extra_spend == spend
    assert fresh.display.observed_at == observed
    assert fresh.display_windows == []

    failed_at = observed + timedelta(minutes=1)
    provider.output = _error(failed_at, "offline")
    fallback = to_view(await poll_quotas([provider], current), failed_at).providers[0]
    assert fallback.monthly_extra_spend == spend
    assert fallback.display.observed_at == observed
    assert fallback.stale_since is None
    assert fallback.error_summary == "Refresh failed"
    assert fallback.display_windows == []
