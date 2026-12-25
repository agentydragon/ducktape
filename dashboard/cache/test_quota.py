import json
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
import pytest_bazel

from dashboard.aiquota.models import (
    AllQuotas,
    FetchSuccess,
    ProviderFetch,
    ProviderQuota,
    QuotaWindow,
    SuccessfulProviderFetch,
)
from dashboard.aiquota.render.view_model import to_view
from dashboard.cache.quota import QuotaCache

if __name__ == "__main__":
    pytest_bazel.main()


@pytest.mark.parametrize("lookup_failed", [False, True])
def test_cache_retains_banked_resets_without_windows(tmp_path: Path, lookup_failed: bool) -> None:
    cache = QuotaCache(path=tmp_path / "cache.json")
    now = datetime.now(UTC)
    result = FetchSuccess(available_reset_credits=2, reset_credit_expiry_lookup_failed=lookup_failed)
    output = ProviderFetch(fetched_at=now, result=result)
    success = SuccessfulProviderFetch(fetched_at=now, result=result)
    cache.write(
        AllQuotas(providers=[ProviderQuota(provider="codex", last_output=output, last_success=success)], fetched_at=now)
    )

    restored = cache.read()
    assert restored is not None
    (provider,) = restored.quotas.providers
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
    provider = restored.quotas.providers[0]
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


def _success(now: datetime, window: QuotaWindow | None = None) -> ProviderFetch:
    return ProviderFetch(fetched_at=now, result=FetchSuccess(windows=[window] if window else []))


def test_cached_view_recomputes_deadlines_without_rewriting_observations(tmp_path: Path) -> None:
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

    cached = cache.read()
    assert cached is not None
    refreshed = to_view(cached.quotas, now)
    assert refreshed.providers[0].display_windows[0].reset_pending
    assert refreshed.providers[0].display.result == view.providers[0].display.result
    assert cache.path.read_text() == original


def test_failed_replace_keeps_previous_snapshot(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    cache = QuotaCache(path=tmp_path / "quotas.json")
    original = AllQuotas(providers=[], fetched_at=datetime.now(UTC))
    cache.write(original)

    def fail_replace(self: Path, target: Path) -> None:
        raise OSError("read-only cache")

    monkeypatch.setattr(Path, "replace", fail_replace)
    cache.write(AllQuotas(providers=[], fetched_at=original.fetched_at + timedelta(minutes=1)))
    cached = cache.read()
    assert cached is not None
    assert cached.quotas == original
    assert list(tmp_path.iterdir()) == [cache.path]
