"""Join upstream source homes to an exact Operations physical placement plan."""

import argparse
import csv
import hashlib
import json
import re
from collections import Counter, defaultdict
from pathlib import Path
from typing import Any

INPUTS = {
    "editor": ("chunk-PN7KOLDJ.js", 1787, "fa1cfc7930fe3c0e2b4d95e6cb14ebde21068014cd92db303622509d9a0d455c"),
    "main": ("main.js", 1628, "226df77e1ed19405ba8bcdcf9172aa8b2050d25877e2fd472ebd3864f0cd33d9"),
}
SOURCE_INVENTORY_COMMIT = "799d9884d6d4e65d05ac84b6c6db05082954c2f6"
SOURCE_INVENTORY_SHA256 = "a6b43aa298996fa913a0933822e114e178c01d6db935f60a4a81ad32ddc4a915"
CANDIDATE_PLAN_SHA256 = "913040916a862f46b1073b25875d09f2cf5dc7ef81233b385462765c3aa1e966"
CANDIDATE = {
    "pull_request": 23384,
    "head_commit": "0ccc8a541eec3ca02c639dac0d76b63740e5aced",
    "merge_commit": "a5989351acfa65f5ae9dd0c4534077c8c6cb43ae",
    "buildbuddy_invocation": "fdda0d7c-fa3c-59a4-96a8-fcc84433b7ff",
    "artifact": "operations_placement_preview.json",
    "artifact_sha256": "f8d5b4c7856adc441cf66abb148992a96a64c81f8c4d8c636ee8218b0c9fd073",
    "status": "accepted",
    "guarantee": "all-outcomes",
}
_HOME_ORIGINS = {"first-party", "source-lowering", "dependency"}


def read_rows(inventory: Path) -> list[dict[str, str]]:
    actual_digest = hashlib.sha256(inventory.read_bytes()).hexdigest()
    if actual_digest != SOURCE_INVENTORY_SHA256:
        raise ValueError("source inventory changed; renew the #22909 evidence")
    with inventory.open(newline="") as stream:
        rows = list(csv.DictReader(stream, delimiter="\t"))
    expected = {(chunk, ordinal) for chunk, (_, count, _) in INPUTS.items() for ordinal in range(count)}
    keys = [(row["chunk"], int(row["ordinal"])) for row in rows]
    if len(keys) != len(set(keys)) or set(keys) != expected:
        raise ValueError("source inventory has missing, extra or duplicate ordinals")
    return rows


def verify_bundle(bundle: Path) -> dict[str, dict[str, str]]:
    result = {}
    for chunk, (filename, _, digest) in INPUTS.items():
        actual = hashlib.sha256((bundle / filename).read_bytes()).hexdigest()
        if actual != digest:
            raise ValueError(f"{chunk}: input bytes changed; renew the source evidence")
        result[chunk] = {"source": filename, "sha256": actual}
    return result


def verify_candidate(candidate: dict[str, Any]) -> None:
    if candidate != CANDIDATE:
        raise ValueError("physical plan is not the pinned #23384 BuildBuddy candidate")


def make_physical_map(
    rows: list[dict[str, str]], report: dict[str, Any]
) -> tuple[dict[tuple[str, int], dict[str, str]], dict[tuple[str, int], dict[str, str]], dict[str, int]]:
    by_key = {(row["chunk"], int(row["ordinal"])): row for row in rows}
    executable = {key for key, row in by_key.items() if row["origin"] != "module-syntax"}
    source_to_chunk = {filename: chunk for chunk, (filename, _, _) in INPUTS.items()}
    placements: dict[tuple[str, int], dict[str, str]] = {}
    plans = report["startupPlans"]
    if {plan["source"] for plan in plans} != set(source_to_chunk):
        raise ValueError("startup plans do not cover the pinned editor and main inputs")

    phase_count = 0
    phase_units = 0
    generated_phase_units = 0
    named_module_units = 0
    retained_units = 0
    for plan in plans:
        chunk = source_to_chunk[plan["source"]]
        retained = plan.get("retained")
        retained_range = set(range(retained["first"], retained["last"] + 1)) if retained else set()
        original_paths = set(plan["originalPathUnits"])
        if not original_paths <= retained_range:
            raise ValueError(f"{chunk}: original-path units escaped the retained interval")
        for phase in plan["phases"]:
            target = phase["target"]
            if not target.startswith(f"{chunk}/"):
                raise ValueError(f"{chunk}: phase target is outside its output tree: {target}")
            is_generated = "/__startup/" in target
            phase_count += 1
            for ordinal in phase["units"]:
                key = (chunk, ordinal)
                if key not in executable or key in placements:
                    raise ValueError(f"{chunk}:{ordinal}: phase repeats or assigns a non-executable unit")
                placements[key] = {"target": target, "placement": "generated_phase" if is_generated else "named_module"}
                phase_units += 1
                if is_generated:
                    generated_phase_units += 1
                else:
                    named_module_units += 1
        for ordinal in retained_range:
            key = (chunk, ordinal)
            if key not in executable or key in placements:
                raise ValueError(f"{chunk}:{ordinal}: retained interval repeats or includes syntax")
            placements[key] = {"target": "", "placement": "residual"}
            retained_units += 1

    for key in executable - placements.keys():
        placements[key] = {"target": "", "placement": "residual"}
    if placements.keys() != executable:
        raise ValueError("physical plan does not assign every executable ordinal exactly once")

    fragments: dict[tuple[str, int], dict[str, str]] = {}
    fragment_count = 0
    split_owners = 0
    moved_units = 0
    for move in report["moves"]:
        chunk = move["chunk"]
        if chunk not in INPUTS:
            raise ValueError(f"out-of-scope owner move in editor/main plan: {chunk}")
        move_units = set(move["units"])
        covered: set[int] = set()
        move_fragments = move["fragments"]
        if len(move_fragments) > 1:
            split_owners += 1
        for fragment in move_fragments:
            target = fragment["target"]
            units = set(fragment["units"])
            if covered & units:
                raise ValueError(f"{chunk}::{move['owner']}: duplicate fragment unit")
            covered |= units
            fragment_count += 1
            for ordinal in units:
                key = (chunk, ordinal)
                if key in fragments:
                    raise ValueError(f"{chunk}:{ordinal}: assigned to multiple owner fragments")
                if placements.get(key, {}).get("target") != target:
                    raise ValueError(f"{chunk}:{ordinal}: owner fragment disagrees with physical phase")
                fragments[key] = {"owner": move["owner"], "target": target}
        if covered != move_units:
            raise ValueError(f"{chunk}::{move['owner']}: fragments do not partition the owner units")
        moved_units += len(move_units)

    counts = {
        "phase_count": phase_count,
        "phase_units": phase_units,
        "generated_phase_units": generated_phase_units,
        "named_module_units": named_module_units,
        "retained_units": retained_units,
        "residual_units": sum(p["placement"] == "residual" for p in placements.values()),
        "owner_moves": sum(move["chunk"] in INPUTS for move in report["moves"]),
        "owner_fragments": fragment_count,
        "split_owners": split_owners,
        "owner_move_units": moved_units,
    }
    return placements, fragments, counts


def source_home(row: dict[str, str], dependency_homes: dict[str, set[str]]) -> set[str]:
    origin = row["origin"]
    if origin in ("first-party", "source-lowering"):
        location = re.sub(r":\d+(?::\d+)?$", "", row["source_location"])
        location = re.sub(r"\.(?:tsx?|jsx?|mjs|cjs)$", "", location)
        home = location.replace("\\", "/").strip("/").casefold()
        if not home:
            raise ValueError(f"{row['chunk']}:{row['ordinal']}: missing source home")
        return {home}
    if origin == "dependency":
        homes = dependency_homes.get(row["source_location"], set())
        if not homes:
            raise ValueError(f"{row['chunk']}:{row['ordinal']}: missing dependency home")
        return homes
    return set()


def module_home(module: str, chunk: str) -> str | None:
    prefix = f"{chunk}/"
    if not module.startswith(prefix):
        return None
    path = module[len(prefix) :]
    path = re.sub(r"\.(?:mjs|js)$", "", path)
    return path.casefold()


def is_within(destination: str, home: str) -> bool:
    return destination == home or destination.startswith(home + "/")


def home_status(origin: str, homes: set[str], module: str, chunk: str, placement: str) -> str:
    if origin not in _HOME_ORIGINS:
        return "not_applicable"
    if placement == "generated_phase":
        return "generated_phase"
    if placement == "residual":
        return "residual"
    destination = module_home(module, chunk)
    if destination is None or not homes:
        return "different"
    if any(is_within(destination, home) for home in homes):
        return "correctly_assigned"
    return "different"


def counts_by_origin(rows: list[dict[str, str]], field: str) -> dict[str, dict[str, int]]:
    counts: dict[str, Counter[str]] = defaultdict(Counter)
    for row in rows:
        counts[row["origin"]][row[field]] += 1
    return {origin: dict(sorted(counter.items())) for origin, counter in sorted(counts.items())}


def refresh(inventory: Path, bundle: Path, candidate_path: Path, output_inventory: Path, output_summary: Path) -> None:
    rows = read_rows(inventory)
    bundle_digests = verify_bundle(bundle)
    candidate_digest = hashlib.sha256(candidate_path.read_bytes()).hexdigest()
    if candidate_digest != CANDIDATE_PLAN_SHA256:
        raise ValueError("physical plan projection changed; renew the #23384 evidence")
    report = json.loads(candidate_path.read_text())
    verify_candidate(report["candidate"])
    placements, fragments, layout_counts = make_physical_map(rows, report)

    source_names = {chunk: filename for chunk, (filename, _, _) in INPUTS.items()}
    dependency_homes: dict[str, set[str]] = defaultdict(set)
    for row in rows:
        if row["origin"] == "dependency":
            home = module_home(row["output_module"], row["chunk"])
            if home:
                dependency_homes[row["source_location"]].add(home)
    for row in rows:
        key = (row["chunk"], int(row["ordinal"]))
        origin = row["origin"]
        previous_module = row["output_module"]
        homes = source_home(row, dependency_homes)
        assignment = placements.get(key)
        fragment = fragments.get(key)

        row["previous_output_module"] = previous_module
        row["upstream_homes"] = json.dumps(sorted(homes), separators=(",", ":"))
        row["fragment_owner"] = fragment["owner"] if fragment else ""
        row["owner_fragment_module"] = fragment["target"] if fragment else ""
        if assignment is None:
            row["output_module"] = ""
            row["physical_home_status"] = "not_applicable"
            row["previous_home_status"] = "not_applicable"
            row["initializer_module"] = ""
            continue

        placement = assignment["placement"]
        current_module = assignment["target"] or source_names[row["chunk"]]
        row["output_module"] = current_module
        row["physical_home_status"] = home_status(origin, homes, current_module, row["chunk"], placement)
        previous_placement = (
            "residual" if previous_module in (row["chunk"], source_names[row["chunk"]]) else "named_module"
        )
        row["previous_home_status"] = home_status(origin, homes, previous_module, row["chunk"], previous_placement)
        row["initializer_module"] = ""

    fieldnames = list(rows[0])
    fieldnames.extend(
        [
            "previous_output_module",
            "upstream_homes",
            "fragment_owner",
            "owner_fragment_module",
            "physical_home_status",
            "previous_home_status",
        ]
    )
    with output_inventory.open("w", newline="") as stream:
        writer = csv.DictWriter(stream, fieldnames=fieldnames, delimiter="\t", lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)

    summary = {
        "candidate": report["candidate"],
        "candidate_plan_sha256": candidate_digest,
        "source_inventory": {"commit": SOURCE_INVENTORY_COMMIT, "sha256": SOURCE_INVENTORY_SHA256},
        "bundle": bundle_digests,
        "inventory": {
            "rows": len(rows),
            "executable_units": len(placements),
            "module_syntax_units": sum(row["origin"] == "module-syntax" for row in rows),
        },
        "physical_layout": layout_counts,
        "upstream_home_status": {
            "previous_snapshot": counts_by_origin(rows, "previous_home_status"),
            "candidate": counts_by_origin(rows, "physical_home_status"),
        },
    }
    output_summary.write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    for argument in ("inventory", "bundle", "candidate", "output_inventory", "output_summary"):
        parser.add_argument(argument, type=Path)
    args = parser.parse_args()
    refresh(args.inventory, args.bundle, args.candidate, args.output_inventory, args.output_summary)


if __name__ == "__main__":
    main()
