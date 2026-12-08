"""Replay the full Excalidraw context-placement trials against Operations."""

import argparse
import csv
import gzip
import hashlib
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from copy import deepcopy
from pathlib import Path

parser = argparse.ArgumentParser()
parser.add_argument("core", type=Path)
parser.add_argument("bundle", type=Path)
parser.add_argument("placements", type=Path)
parser.add_argument("authored_report", type=Path)
parser.add_argument("trials", type=Path)
parser.add_argument("work", type=Path)
parser.add_argument("artifacts", type=Path)
parser.add_argument("--jobs", type=int, default=1)
parser.add_argument("--trial", action="append")
parser.add_argument("--browser-empty-import-map", action="store_true")
options = parser.parse_args()
options.work.mkdir(exist_ok=True, parents=True)
options.artifacts.mkdir(exist_ok=True, parents=True)
placements = json.loads(options.placements.read_text())
authored = json.loads(options.authored_report.read_text())
assert authored["status"] == "accepted"
chunk_paths = {m["chunk"]: m["source"] for m in authored["moves"]}
assert len(chunk_paths) == 9
assert chunk_paths.keys() == {c["chunk_id"] for c in placements["placements"]}
for chunk in placements["placements"]:
    content = (options.bundle / chunk_paths[chunk["chunk_id"]]).read_bytes()
    assert hashlib.sha256(content).hexdigest() == chunk["source_sha256"]


def authored_moves(report):
    return {
        (row["chunk"], ordinal, row["owner"]): row.get("members", {}).get(str(ordinal), {})
        for row in report["moves"]
        for ordinal in row["units"]
    }


assert authored_moves(authored) == {
    (c["chunk_id"], u["ordinal"], u["owner"]): u.get("members", {})
    for c in placements["placements"]
    for u in c["units"]
    if u["owner"] is not None
}


def rename_bindings(report):
    return {(row["module"], row["binding"], row["to"]) for row in report["renames"]}


def read_trials(path):
    with path.open(newline="") as stream:
        for row in csv.DictReader(stream, delimiter="\t"):
            changes: list[tuple[int, str]] = []
            for group in row["placements"].split(";") if row["placements"] else []:
                owner, ordinals = group.split("=")
                changes.extend((int(ordinal), owner) for ordinal in ordinals.split(","))
            yield {
                "id": row["id"],
                "names": row["labels"].split(";"),
                "changes": sorted(changes),
                "orderTail": row["order_tail"].split(";") if row["order_tail"] else [],
            }


def layout(trial):
    candidate = deepcopy(placements)
    main = next(chunk for chunk in candidate["placements"] if chunk["chunk_id"] == "main")
    for ordinal, owner in trial["changes"]:
        assert main["units"][ordinal]["ordinal"] == ordinal
        main["units"][ordinal]["owner"] = owner
        if owner not in main["import_order"]:
            main["import_order"].append(owner)
    for owner in trial.get("orderTail", []):
        main["import_order"].remove(owner)
        main["import_order"].append(owner)
    return candidate


def run(trial):
    name = trial["id"]
    input_path = options.work / f"{name}.json"
    input_path.write_text(json.dumps(layout(trial)))
    output_path = options.work / f"out-{name}"
    cmd = [
        str(options.core),
        "--placement-only",
        "--renames=on",
        "--host-promise",
        "ecmascript",
        "--host-promise",
        "import-meta-absent-env",
        "--placements",
        str(input_path),
        *[arg for chunk, source in chunk_paths.items() for arg in ("--chunk", f"{chunk}={source}")],
        str(options.bundle / "main.js"),
        str(output_path),
    ]
    if options.browser_empty_import_map:
        cmd.insert(1, "--browser-empty-import-map")
    env = {**os.environ, "TMPDIR": str(options.work), "MIMALLOC_ALLOW_THP": "0"}
    completed = subprocess.run(cmd, capture_output=True, text=True, env=env, check=False, timeout=180)
    try:
        verdict = json.loads(completed.stdout)
    except ValueError as error:
        raise RuntimeError(f"{name}: CLI exit {completed.returncode}: {completed.stderr}") from error
    accepted = verdict["status"] == "accepted"
    assert completed.returncode == (0 if accepted else 1), (name, verdict["status"], completed.stderr)
    if name == "000":
        assert accepted, verdict.get("reason")
        assert authored_moves(verdict) == authored_moves(authored)
        assert verdict["modules"] == authored["modules"]
        assert rename_bindings(verdict) == rename_bindings(authored)
        assert {row["target"]: row["importOrder"] for row in verdict["moves"]} == {
            row["target"]: row["importOrder"] for row in authored["moves"]
        }
    if accepted:
        runs = authored_moves(verdict)
        for ordinal, owner in trial["changes"]:
            assert ("main", ordinal, owner) in runs
        assert output_path.is_dir()
    else:
        assert verdict.get("refusal") or verdict.get("batchRefusal"), (name, verdict.get("reason"))
        assert not output_path.exists(), name
    output = options.artifacts / f"{name}.json.gz"
    with gzip.open(output, "wt") as f:
        f.write(completed.stdout)
    refusal = verdict.get("batchRefusal") or verdict.get("refusal") or {}
    schedule = refusal.get("scheduleFailure") or {}
    result = {
        **trial,
        "status": verdict["status"],
        "reason": refusal.get("reason", "").split("; module evaluation order")[0],
        "witness": {key: schedule[key] for key in ("obligation", "pivotUnit", "exactExchange") if key in schedule},
        "moveCount": len(verdict.get("moves", [])) if accepted else 0,
    }
    print(json.dumps({k: result[k] for k in ("id", "status", "reason")}), flush=True)
    return result


trials = list(read_trials(options.trials))
control, *variants = trials
assert control["id"] == "000"
results = [run(control)]
if options.trial:
    variants = [r for r in variants if set(r["names"]).intersection(options.trial)]
    assert variants
with ThreadPoolExecutor(max_workers=options.jobs) as io:
    results.extend(io.map(run, variants))
(options.artifacts / "results.json").write_text(json.dumps(results, indent=2) + "\n")
print(json.dumps({"trials": len(results), "accepted": sum(r["status"] == "accepted" for r in results)}), flush=True)
