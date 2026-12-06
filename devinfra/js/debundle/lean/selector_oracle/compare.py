"""Compare Rust and Lean selector resolver exports without retaining corpus data."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any, cast


def _read_json(path: Path) -> tuple[bytes, Any]:
    raw = path.read_bytes()
    try:
        parsed = json.loads(raw)
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ValueError(f"{path}: invalid JSON: {exc}") from exc
    return raw, parsed


def _placements(value: object) -> list[dict[str, Any]]:
    if isinstance(value, dict) and isinstance(value.get("placements"), list):
        rows = value["placements"]
    elif isinstance(value, dict) and "chunk_id" in value:
        rows = [value]
    else:
        raise ValueError("placement JSON must contain a placement or placements array")

    if not rows or any(not isinstance(row, dict) for row in rows):
        raise ValueError("placement JSON must contain at least one placement object")
    return cast(list[dict[str, Any]], rows)


def _fingerprints(value: Any) -> dict[str, str]:
    fingerprints: dict[str, str] = {}
    for row in _placements(value):
        chunk = row.get("chunk_id")
        digest = row.get("source_sha256")
        if not isinstance(chunk, str) or not isinstance(digest, str):
            raise ValueError("each placement must contain chunk_id and source_sha256")
        if chunk in fingerprints:
            raise ValueError(f"placement JSON contains duplicate chunk_id {chunk!r}")
        fingerprints[chunk] = digest
    return fingerprints


def _first_difference(left: Any, right: Any, path: str = "$") -> str | None:
    if type(left) is not type(right):
        return path
    if isinstance(left, dict):
        if left.keys() != right.keys():
            return path
        for key in left:
            difference = _first_difference(left[key], right[key], f"{path}.{key}")
            if difference is not None:
                return difference
        return None
    if isinstance(left, list):
        if len(left) != len(right):
            return f"{path} (array length)"
        for index, (left_item, right_item) in enumerate(zip(left, right, strict=True)):
            difference = _first_difference(left_item, right_item, f"{path}[{index}]")
            if difference is not None:
                return difference
        return None
    return None if left == right else path


def compare_exports(
    rust_placement: Path,
    rust_outcomes: Path,
    lean_placement: Path,
    lean_outcomes: Path,
) -> tuple[bool, list[str]]:
    """Compare canonical placement and selector outcomes for the same source bytes."""
    rust_placement_bytes, rust_placement_json = _read_json(rust_placement)
    rust_outcomes_bytes, rust_outcomes_json = _read_json(rust_outcomes)
    lean_placement_bytes, lean_placement_json = _read_json(lean_placement)
    lean_outcomes_bytes, lean_outcomes_json = _read_json(lean_outcomes)

    rust_fingerprints = _fingerprints(rust_placement_json)
    lean_fingerprints = _fingerprints(lean_placement_json)
    if rust_fingerprints != lean_fingerprints:
        return False, [
            "source inputs differ; refusing to compare resolver output "
            f"({len(rust_fingerprints)} Rust chunks, {len(lean_fingerprints)} Lean chunks)"
        ]
    if not isinstance(rust_outcomes_json, list) or not isinstance(lean_outcomes_json, list):
        raise ValueError("outcome JSON must be an array")

    reports: list[str] = [f"source inputs: same ({len(rust_fingerprints)} chunks)"]
    identical = True
    for name, rust_bytes, rust_json, lean_bytes, lean_json in (
        (
            "placement",
            rust_placement_bytes,
            rust_placement_json,
            lean_placement_bytes,
            lean_placement_json,
        ),
        ("outcomes", rust_outcomes_bytes, rust_outcomes_json, lean_outcomes_bytes, lean_outcomes_json),
    ):
        if rust_bytes == lean_bytes:
            reports.append(f"{name}: byte-identical")
            continue
        difference = _first_difference(rust_json, lean_json)
        if difference is None:
            reports.append(f"{name}: structurally identical (different JSON formatting)")
        else:
            identical = False
            reports.append(f"{name}: differs at {difference}")
    return identical, reports


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--rust-placement", type=Path, required=True)
    parser.add_argument("--rust-outcomes", type=Path, required=True)
    parser.add_argument("--lean-placement", type=Path, required=True)
    parser.add_argument("--lean-outcomes", type=Path, required=True)
    args = parser.parse_args(argv)

    try:
        identical, reports = compare_exports(
            args.rust_placement,
            args.rust_outcomes,
            args.lean_placement,
            args.lean_outcomes,
        )
    except (OSError, ValueError) as exc:
        print(f"selector oracle: {exc}", file=sys.stderr)
        return 2

    print("\n".join(reports))
    return 0 if identical else 1


if __name__ == "__main__":
    raise SystemExit(main())
