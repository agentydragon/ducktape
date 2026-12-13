"""One-step calibration windows and the baseline file consumed by plot_compare.py."""

import json
import os
import subprocess
from pathlib import Path

import pytest_bazel
from python.runfiles import Runfiles

from finance.augur.x.pm_reifier.evidence_series import (
    N_HIST,
    T0,
    WIRE_SOURCES,
    monthly_levels_by_wire,
    one_step_windows,
)

_PACKAGE = "finance/augur/x/pm_reifier"


def test_history_excludes_incomplete_months_and_the_target(synthetic_evidence_dir: Path) -> None:
    levels = monthly_levels_by_wire()
    del levels["sp500"]["2024-07"]
    windows = dict(one_step_windows(levels))
    assert min(windows) == "2024-08"
    history = windows["2024-08"]
    assert len(history) == N_HIST
    assert max(history) == T0


def test_baseline_writes_scores_beside_the_plot(
    synthetic_evidence_dir: Path, tmp_path: Path, runfiles: Runfiles
) -> None:
    package = tmp_path / _PACKAGE
    package.mkdir(parents=True)
    subprocess.run(
        [runfiles.root() / "ducktape" / _PACKAGE / "backtest_statespace_bin"],
        env={**os.environ, "BUILD_WORKSPACE_DIRECTORY": str(tmp_path), "BUILD_WORKING_DIRECTORY": str(package)},
        check=True,
    )
    summary = json.loads((package / "results/backtest_statespace.json").read_text())
    assert summary["anchor"] == T0
    assert summary["steps"] == len(summary["per_step"]) > 0
    for step in summary["per_step"]:
        assert step["month"] > T0
        assert step["pits"].keys() == WIRE_SOURCES.keys()
        assert all(0 <= p <= 1 for p in step["pits"].values())


if __name__ == "__main__":
    pytest_bazel.main()
