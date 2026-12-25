"""Shared aiquota render test fixtures, validated as production quota models."""

from collections.abc import Mapping
from datetime import UTC, datetime
from functools import cache
from pathlib import Path
from typing import Any

import yaml
from python.runfiles import Runfiles

from dashboard.aiquota.models import AllQuotas, FetchSuccess, ProviderFetch, ProviderQuota, QuotaWindow
from dashboard.aiquota.render.view_model import AllQuotasView, to_view

# Scenario suffix, visible by default, count known. Each surface checks its own details UI.
BANKED_RESET_CASES = (
    ("ordinary", False, True),
    ("exhausted", True, True),
    ("pending", False, True),
    ("unknown", False, False),
)


@cache
def fixture_paths() -> Mapping[str, Path]:
    """Use the same declared YAML scenarios for CLI snapshots, GNOME and the browser."""
    directory = Runfiles.CreateOrRaise().root() / "ducktape/dashboard/aiquota/testing/fixtures"
    paths = {path.stem: path for path in sorted(directory.glob("*.yaml"))}
    if not paths:
        raise ValueError(f"No AIQuota scenarios in {directory}")
    return paths


def _load(path: Path) -> AllQuotas:
    return AllQuotas.model_validate(yaml.safe_load(path.read_text()))


def quota_fixture(name: str) -> AllQuotas:
    return _load(fixture_paths()[name])


def meter_quota_view(used_percent: float) -> AllQuotasView:
    now = datetime(2026, 1, 15, 12, tzinfo=UTC)
    quotas = AllQuotas(
        fetched_at=now,
        providers=[
            ProviderQuota(
                provider="codex",
                last_output=ProviderFetch(
                    fetched_at=now,
                    result=FetchSuccess(
                        windows=[QuotaWindow(used_percent=used_percent, reset_seconds=9000, window_seconds=18000)]
                    ),
                ),
            )
        ],
    )
    return to_view(quotas, now)


def load_quota_view_fixture(path: Path, *, now: datetime | None = None) -> dict[str, Any]:
    """Return the same derived wire view used by `/api/quota/v1/quotas` and the desktop daemon."""
    quotas = _load(path)
    return to_view(quotas, now if now is not None else quotas.fetched_at).model_dump(mode="json")
