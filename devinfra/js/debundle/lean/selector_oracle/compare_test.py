"""The oracle compares exact resolver artifacts and guards source identity."""

import json
from pathlib import Path

import pytest_bazel

from devinfra.js.debundle.lean.selector_oracle.compare import compare_exports


def _write(path: Path, value: object) -> Path:
    path.write_text(json.dumps(value, separators=(",", ":")) + "\n")
    return path


def _exports(root: Path, source_sha256: str = "same-source") -> tuple[Path, Path]:
    root.mkdir(parents=True)
    placement = _write(
        root / "placement.json",
        {
            "placements": [
                {
                    "chunk_id": "main",
                    "source_sha256": source_sha256,
                    "units": [],
                }
            ]
        },
    )
    outcomes = _write(
        root / "outcomes.json",
        [{"chunk": "main", "outcome": {"kind": "resolved", "resolved_by": "own_selector"}}],
    )
    return placement, outcomes


def test_exact_public_exports_are_byte_identical(tmp_path: Path) -> None:
    rust_placement, rust_outcomes = _exports(tmp_path / "rust")
    lean_placement, lean_outcomes = _exports(tmp_path / "lean")

    identical, reports = compare_exports(
        rust_placement,
        rust_outcomes,
        lean_placement,
        lean_outcomes,
    )

    assert identical
    assert reports == [
        "source inputs: same (1 chunks)",
        "placement: byte-identical",
        "outcomes: byte-identical",
    ]



def test_json_formatting_does_not_change_parity(tmp_path: Path) -> None:
    rust_placement, rust_outcomes = _exports(tmp_path / "rust")
    lean_placement, lean_outcomes = _exports(tmp_path / "lean")
    lean_placement.write_text(json.dumps(json.loads(lean_placement.read_text()), indent=2))
    identical, reports = compare_exports(rust_placement, rust_outcomes, lean_placement, lean_outcomes)
    assert identical
    assert reports[1] == "placement: structurally identical (different JSON formatting)"

def test_different_captured_sources_are_not_compared(tmp_path: Path) -> None:
    rust_placement, rust_outcomes = _exports(tmp_path / "rust", "source-a")
    lean_placement, lean_outcomes = _exports(tmp_path / "lean", "source-b")

    identical, reports = compare_exports(
        rust_placement,
        rust_outcomes,
        lean_placement,
        lean_outcomes,
    )

    assert not identical
    assert reports == [
        "source inputs differ; refusing to compare resolver output (1 Rust chunks, 1 Lean chunks)"
    ]


def test_outcome_mismatch_reports_location_without_values(tmp_path: Path) -> None:
    rust_placement, rust_outcomes = _exports(tmp_path / "rust")
    lean_placement, lean_outcomes = _exports(tmp_path / "lean")
    _write(rust_outcomes, [{"chunk": "main", "outcome": {"kind": "no_match"}}])
    _write(lean_outcomes, [{"chunk": "main", "outcome": {"kind": "ambiguous"}}])

    identical, reports = compare_exports(
        rust_placement,
        rust_outcomes,
        lean_placement,
        lean_outcomes,
    )

    assert not identical
    assert reports[-1] == "outcomes: differs at $[0].outcome.kind"
    assert all("sampleEntity" not in report for report in reports)


if __name__ == "__main__":
    pytest_bazel.main()
