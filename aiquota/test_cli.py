from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
import pytest
import pytest_bazel
from typer.testing import CliRunner

from aiquota import cli
from aiquota.cache import QuotaCache, QuotaService
from aiquota.config import Config, RemoteAPISettings
from aiquota.models import AllQuotas, FetchSuccess, ProviderFetch, ProviderQuota, QuotaWindow
from aiquota.remote import QuotaAPIClient
from aiquota.render.view_model import AllQuotasView, to_view


def test_details_option_works_for_default_and_explicit_fetch(monkeypatch: pytest.MonkeyPatch) -> None:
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

    class Service:
        async def fetch_view(self) -> AllQuotasView:
            return view

    monkeypatch.setattr(cli, "load_config", lambda _path: Config())
    monkeypatch.setattr(cli, "QuotaService", lambda **_kwargs: Service())
    runner = CliRunner()
    default = runner.invoke(cli.app, [])
    assert default.exit_code == 0, default.output
    assert "pace" not in default.output
    for args in (["--details"], ["--details", "fetch"], ["fetch", "--details"]):
        detailed = runner.invoke(cli.app, args)
        assert detailed.exit_code == 0, detailed.output
        assert "pace +10 pp" in detailed.output


def test_cli_shows_reason_for_failed_cached_request(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    now = datetime.now(UTC)
    cache = QuotaCache(path=tmp_path / "quotas.json")
    cache.write(
        AllQuotas(
            fetched_at=now - timedelta(minutes=3),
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
    service = QuotaService(config=Config(remote_api=RemoteAPISettings(url="https://aiquota.test")), cache=cache)

    async def fail_fetch(_self: QuotaAPIClient) -> AllQuotasView:
        raise httpx.ReadTimeout("")

    monkeypatch.setattr(QuotaAPIClient, "fetch", fail_fetch)
    monkeypatch.setattr(cli, "load_config", lambda _path: Config())
    monkeypatch.setattr(cli, "QuotaService", lambda **_kwargs: service)
    result = CliRunner().invoke(cli.app, [])
    assert result.exit_code == 0, result.output
    assert "Offline · cached snapshot from 3m ago" in result.output
    assert "Timed out waiting for the AIQuota server response" in result.output
    assert "Stale data" not in result.output


if __name__ == "__main__":
    pytest_bazel.main()
