from __future__ import annotations

from datetime import date
from pathlib import Path

import pytest
import pytest_bazel

from finance.calendar_months import offset_calendar_month
from x.loom.gym.monthly_series import AnchorGrid, MonthlySeries, load_series, month_end, validate_known_history

# 2020-05 is a hole (mimics the BLS Oct-2025 CPI gap).
HOLEY = MonthlySeries(
    series_id="holey",
    description="test holey",
    unit="units",
    provenance="synthetic",
    values={date(2020, 3, 1): 104.0, date(2020, 4, 1): 106.0, date(2020, 6, 1): 110.0, date(2020, 7, 1): 112.0},
)


def test_month_arithmetic() -> None:
    assert offset_calendar_month(date(2024, 11, 1), 2) == date(2025, 1, 1)
    assert month_end(date(2024, 2, 1)) == date(2024, 2, 29)


@pytest.mark.parametrize("step", [0, -1])
def test_anchor_grid_rejects_non_advancing_steps(step: int) -> None:
    with pytest.raises(ValueError, match="anchor step"):
        next(AnchorGrid(date(2020, 3, 1), step).through(date(2020, 6, 1)))


def test_observed_months_exclude_anchor_and_keep_horizon_despite_gaps() -> None:
    assert HOLEY.observed_after(date(2020, 3, 1), 3) == [106.0, 110.0]
    assert HOLEY.observed_after(date(2020, 4, 1), 1) == []


def test_validate_known_history_rejects_bad_data() -> None:
    good = {date(2024, 11, 1): 6032.38, date(2024, 12, 1): 5881.63}
    validate_known_history("sp500", good)
    with pytest.raises(ValueError, match="bad evidence data"):
        validate_known_history("sp500", good | {date(2024, 12, 1): 1234.0})


def test_load_series_requires_evidence_files(tmp_path: Path) -> None:
    # load_series reads the augur-evidence checkout; a missing file must surface,
    # not silently produce an empty series.
    with pytest.raises(RuntimeError):
        load_series(tmp_path)


if __name__ == "__main__":
    pytest_bazel.main()
