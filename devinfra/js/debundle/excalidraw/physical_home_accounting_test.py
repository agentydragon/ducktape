"""Check the physical home join against the pinned external Operations candidate."""

import csv
import hashlib
import json
import os
import re
from collections import Counter, defaultdict
from pathlib import Path

import pytest_bazel
from python.runfiles import Runfiles

_CANDIDATE = {
    "pull_request": 23384,
    "head_commit": "0ccc8a541eec3ca02c639dac0d76b63740e5aced",
    "merge_commit": "a5989351acfa65f5ae9dd0c4534077c8c6cb43ae",
    "buildbuddy_invocation": "fdda0d7c-fa3c-59a4-96a8-fcc84433b7ff",
    "artifact": "operations_placement_preview.json",
    "artifact_sha256": "f8d5b4c7856adc441cf66abb148992a96a64c81f8c4d8c636ee8218b0c9fd073",
    "status": "accepted",
    "guarantee": "all-outcomes",
}
_SOURCE_INVENTORY_COMMIT = "799d9884d6d4e65d05ac84b6c6db05082954c2f6"
_SOURCE_INVENTORY_SHA256 = "a6b43aa298996fa913a0933822e114e178c01d6db935f60a4a81ad32ddc4a915"
_CANDIDATE_PLAN_SHA256 = "913040916a862f46b1073b25875d09f2cf5dc7ef81233b385462765c3aa1e966"
_INPUTS = {
    "editor": ("chunk-PN7KOLDJ.js", 1787, "fa1cfc7930fe3c0e2b4d95e6cb14ebde21068014cd92db303622509d9a0d455c"),
    "main": ("main.js", 1628, "226df77e1ed19405ba8bcdcf9172aa8b2050d25877e2fd472ebd3864f0cd33d9"),
}
_HOME_ORIGINS = {"first-party", "source-lowering", "dependency"}


def _resolve(runfiles: Runfiles, env: str) -> Path:
    path = runfiles.Rlocation(os.environ[env])
    assert path is not None
    return Path(path)


def _module_home(module: str, chunk: str) -> str | None:
    prefix = f"{chunk}/"
    if not module.startswith(prefix):
        return None
    return re.sub(r"\.(?:mjs|js)$", "", module[len(prefix) :]).casefold()


def _status(origin: str, module: str, chunk: str, homes: list[str], placement: str) -> str:
    if origin not in _HOME_ORIGINS:
        return "not_applicable"
    if placement == "generated_phase":
        return "generated_phase"
    if placement == "residual":
        return "residual"
    destination = _module_home(module, chunk)
    return (
        "correctly_assigned"
        if destination is not None and any(destination == home or destination.startswith(home + "/") for home in homes)
        else "different"
    )


def test_physical_home_accounting(runfiles: Runfiles) -> None:
    candidate_path = _resolve(runfiles, "CANDIDATE")
    source_inventory_path = _resolve(runfiles, "SOURCE_INVENTORY")
    candidate = json.loads(candidate_path.read_text())
    input_rows = list(csv.DictReader(source_inventory_path.open(), delimiter="\t"))
    assert hashlib.sha256(candidate_path.read_bytes()).hexdigest() == _CANDIDATE_PLAN_SHA256
    assert hashlib.sha256(source_inventory_path.read_bytes()).hexdigest() == _SOURCE_INVENTORY_SHA256
    summary = json.loads(_resolve(runfiles, "SUMMARY").read_text())
    output_rows = list(csv.DictReader(_resolve(runfiles, "OUTPUT_INVENTORY").open(), delimiter="\t"))

    assert candidate["candidate"] == _CANDIDATE
    assert summary["candidate"] == _CANDIDATE
    assert summary["candidate_plan_sha256"] == _CANDIDATE_PLAN_SHA256
    assert summary["source_inventory"] == {"commit": _SOURCE_INVENTORY_COMMIT, "sha256": _SOURCE_INVENTORY_SHA256}
    by_input = {(row["chunk"], int(row["ordinal"])): row for row in input_rows}
    by_output = {(row["chunk"], int(row["ordinal"])): row for row in output_rows}
    assert len(by_input) == len(input_rows) == len(by_output) == len(output_rows) == 3415
    assert by_input.keys() == by_output.keys()
    assert summary["inventory"] == {"rows": 3415, "executable_units": 3401, "module_syntax_units": 14}
    assert summary["bundle"] == {
        chunk: {"source": filename, "sha256": digest} for chunk, (filename, _, digest) in _INPUTS.items()
    }

    executable = {key for key, row in by_input.items() if row["origin"] != "module-syntax"}
    source_to_chunk = {filename: chunk for chunk, (filename, _, _) in _INPUTS.items()}
    physical: dict[tuple[str, int], tuple[str, str]] = {}
    for plan in candidate["startupPlans"]:
        chunk = source_to_chunk[plan["source"]]
        for phase in plan["phases"]:
            placement = "generated_phase" if "/__startup/" in phase["target"] else "named_module"
            for ordinal in phase["units"]:
                key = (chunk, ordinal)
                assert key in executable
                assert key not in physical
                physical[key] = (phase["target"], placement)
        retained = plan.get("retained")
        if retained:
            for ordinal in range(retained["first"], retained["last"] + 1):
                key = (chunk, ordinal)
                assert key in executable
                assert key not in physical
                physical[key] = (_INPUTS[chunk][0], "residual")
    for key in executable - physical.keys():
        physical[key] = (_INPUTS[key[0]][0], "residual")
    assert physical.keys() == executable

    dependency_homes: dict[str, set[str]] = defaultdict(set)
    for row in input_rows:
        if row["origin"] == "dependency":
            home = _module_home(row["output_module"], row["chunk"])
            if home:
                dependency_homes[row["source_location"]].add(home)

    fragments: dict[tuple[str, int], tuple[str, str]] = {}
    fragment_count = 0
    split_owners = 0
    for move in candidate["moves"]:
        chunk = move["chunk"]
        assert chunk in _INPUTS
        assert set(move["units"]) == {unit for fragment in move["fragments"] for unit in fragment["units"]}
        split_owners += len(move["fragments"]) > 1
        fragment_count += len(move["fragments"])
        for fragment in move["fragments"]:
            for ordinal in fragment["units"]:
                key = (chunk, ordinal)
                assert key not in fragments
                assert physical[key][0] == fragment["target"]
                fragments[key] = (move["owner"], fragment["target"])

    previous_counts: dict[str, Counter[str]] = defaultdict(Counter)
    candidate_counts: dict[str, Counter[str]] = defaultdict(Counter)
    physical_counts: Counter[str] = Counter()
    for key, source_row in by_input.items():
        row = by_output[key]
        chunk = row["chunk"]
        origin = row["origin"]
        source_module = _INPUTS[chunk][0]
        if key not in executable:
            assert row["output_module"] == ""
            assert row["physical_home_status"] == row["previous_home_status"] == "not_applicable"
            previous_counts[origin][row["previous_home_status"]] += 1
            candidate_counts[origin][row["physical_home_status"]] += 1
            continue

        target, placement = physical[key]
        expected_module = target or source_module
        assert row["output_module"] == expected_module
        assert row["previous_output_module"] == source_row["output_module"]
        owner_fragment = fragments.get(key)
        assert row["fragment_owner"] == (owner_fragment[0] if owner_fragment else "")
        assert row["owner_fragment_module"] == (owner_fragment[1] if owner_fragment else "")
        homes = json.loads(row["upstream_homes"])
        if origin in ("first-party", "source-lowering"):
            source = re.sub(r":\d+(?::\d+)?$", "", source_row["source_location"])
            expected_homes = [re.sub(r"\.(?:tsx?|jsx?|mjs|cjs)$", "", source).replace("\\", "/").strip("/").casefold()]
        elif origin == "dependency":
            expected_homes = sorted(dependency_homes[source_row["source_location"]])
        else:
            expected_homes = []
        assert homes == expected_homes
        assert row["physical_home_status"] == _status(origin, expected_module, chunk, homes, placement)

        old_module = source_row["output_module"]
        old_placement = "residual" if old_module in (chunk, source_module) else "named_module"
        assert row["previous_home_status"] == _status(origin, old_module, chunk, homes, old_placement)
        previous_counts[origin][row["previous_home_status"]] += 1
        candidate_counts[origin][row["physical_home_status"]] += 1
        physical_counts[placement] += 1

    expected_previous = {origin: dict(sorted(counts.items())) for origin, counts in sorted(previous_counts.items())}
    expected_candidate = {origin: dict(sorted(counts.items())) for origin, counts in sorted(candidate_counts.items())}
    assert summary["upstream_home_status"] == {"previous_snapshot": expected_previous, "candidate": expected_candidate}
    assert summary["physical_layout"]["phase_count"] == sum(len(plan["phases"]) for plan in candidate["startupPlans"])
    assert summary["physical_layout"]["phase_units"] == sum(
        len(phase["units"]) for plan in candidate["startupPlans"] for phase in plan["phases"]
    )
    assert summary["physical_layout"]["owner_moves"] == len(candidate["moves"])
    assert summary["physical_layout"]["owner_move_units"] == sum(len(move["units"]) for move in candidate["moves"])
    assert summary["physical_layout"]["owner_fragments"] == fragment_count
    assert summary["physical_layout"]["split_owners"] == split_owners
    assert summary["physical_layout"]["generated_phase_units"] == physical_counts["generated_phase"]
    assert summary["physical_layout"]["residual_units"] == physical_counts["residual"]
    assert summary["physical_layout"]["named_module_units"] == physical_counts["named_module"]
    assert fragment_count > len(candidate["moves"])
    assert split_owners > 0
    assert physical_counts["generated_phase"] > 0
    assert physical_counts["residual"] > 0
    assert physical_counts["named_module"] > 0
    for origin in _HOME_ORIGINS:
        assert candidate_counts[origin]["different"] == 0
        assert candidate_counts[origin]["correctly_assigned"] > 0
    assert any(row["physical_home_status"] == "correctly_assigned" and row["fragment_owner"] for row in output_rows)


if __name__ == "__main__":
    pytest_bazel.main()
