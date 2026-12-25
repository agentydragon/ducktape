from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
import pytest_bazel
from typer.testing import CliRunner

from dashboard.aiquota.models import AllQuotas, FetchSuccess, ProviderFetch, ProviderQuota, QuotaWindow
from dashboard.aiquota.render.view_model import AllQuotasView, to_view
from dashboard.cache.quota import QuotaCache
from dashboard.cli import main, quota
from dashboard.dbus.session import StreamState


def test_details_option(monkeypatch: pytest.MonkeyPatch) -> None:
    now = datetime(2026, 1, 15, 12, tzinfo=UTC)
    view = to_view(
        AllQuotas(
            fetched_at=now,
            providers=[
                ProviderQuota(
                    provider="codex",
                    last_output=ProviderFetch(
                        fetched_at=now,
                        result=FetchSuccess(
                            windows=[QuotaWindow(used_percent=60, reset_seconds=9000, window_seconds=18000)]
                        ),
                    ),
                )
            ],
        ),
        now,
    )

    async def read() -> tuple[AllQuotasView, StreamState]:
        return view, StreamState(status="live", observed_at=now.timestamp())

    monkeypatch.setattr(quota, "read_snapshot", read)
    runner = CliRunner()
    default = runner.invoke(main.app, ["aiquota"])
    assert default.exit_code == 0, default.output
    assert "pace" not in default.output
    detailed = runner.invoke(main.app, ["aiquota", "--details"])
    assert detailed.exit_code == 0, detailed.output
    assert "pace +10 pp" in detailed.output
    compact = runner.invoke(main.app, ["aiquota", "tmux"])
    assert compact.exit_code == 0, compact.output
    assert "O:60%" in compact.output


def test_cli_shows_reason_for_failed_cached_request(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    now = datetime.now(UTC)
    cache = QuotaCache(path=tmp_path / "quotas.json")
    cache.write(
        AllQuotas(
            fetched_at=now - timedelta(seconds=15),
            providers=[
                ProviderQuota(
                    provider="codex",
                    last_output=ProviderFetch(
                        fetched_at=now - timedelta(minutes=3),
                        result=FetchSuccess(
                            windows=[QuotaWindow(used_percent=60, reset_seconds=9000, window_seconds=18000)]
                        ),
                    ),
                )
            ],
        )
    )
    monkeypatch.setattr(quota, "QuotaCache", lambda: cache)
    monkeypatch.delenv("DASHBOARD_BEARER_TOKEN", raising=False)

    class Offline:
        async def connect(self) -> None:
            raise OSError("No session bus")

    monkeypatch.setattr(quota, "MessageBus", Offline)
    result = CliRunner().invoke(main.app, ["aiquota"])
    assert result.exit_code == 0, result.output
    assert "offline · cached data · oldest reading 3m ago" in result.output
    assert "No session bus" in result.output
    assert "60%" in result.output


if __name__ == "__main__":
    pytest_bazel.main()
