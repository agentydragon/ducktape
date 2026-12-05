"""Check the runtime interface and spending accounting on a stipulated panel."""

import json
import subprocess
from pathlib import Path

import pytest_bazel
from python.runfiles import Runfiles

from finance.augur.x.reserve_allocation.run import Config, run

PACKAGE = "finance/augur/x/reserve_allocation"


def artifact(name: str, runfiles: Runfiles) -> Path:
    return runfiles.root() / "ducktape" / PACKAGE / name


def test_cli_replays_same_windows_and_records_actual_spending(tmp_path: Path, runfiles: Runfiles) -> None:
    output = tmp_path / "results"
    subprocess.run(
        [
            str(artifact("run_bin", runfiles)),
            "--config",
            str(artifact("example.json", runfiles)),
            "--panel",
            str(artifact("example_panel.csv", runfiles)),
            "--output-dir",
            str(output),
        ],
        check=True,
    )
    data = json.loads((output / "trajectories.json").read_text())
    stock, mixed = data["cases"]
    assert [path["start_year"] for path in stock["paths"]] == [2000, 2001, 2002]
    assert [path["start_year"] for path in mixed["paths"]] == [2000, 2001, 2002]
    assert stock["paths"][0]["years"] == mixed["paths"][0]["years"]
    first = stock["paths"][0]["years"][0]
    # Starts at $125,000, consumes $10,000 and transfers $2,500 in modeled taxes.
    assert first == {
        "ending_assets": 11_250_000,
        "spending_paid": 1_000_000,
        "planned_cut": 0,
        "protected_shortfall": 0,
    }
    assert stock["paths"][2]["years"][2]["planned_cut"] > mixed["paths"][2]["years"][2]["planned_cut"]


def test_exhausted_path_records_partial_then_zero_spending(tmp_path: Path, runfiles: Runfiles) -> None:
    data = json.loads(artifact("example.json", runfiles).read_text())
    data["initial_gross_draw_bps"] = 9000
    data["spending_guardrail_bps"] = 10_000
    output = tmp_path / "results"
    run(Config.model_validate(data), artifact("example_panel.csv", runfiles), output)
    path = json.loads((output / "trajectories.json").read_text())["cases"][0]["paths"][0]["years"]
    assert path[0]["spending_paid"] == 1_000_000
    assert 0 < path[1]["spending_paid"] < 800_000
    assert path[1]["spending_paid"] + path[1]["protected_shortfall"] == 800_000
    assert path[2]["spending_paid"] == path[2]["ending_assets"] == 0
    assert path[2]["protected_shortfall"] == 800_000


if __name__ == "__main__":
    pytest_bazel.main()
