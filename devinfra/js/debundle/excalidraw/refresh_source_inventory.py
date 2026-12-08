"""Join the pinned editor/main source inventory to an accepted Operations verdict."""

import argparse
import csv
import hashlib
import json
from pathlib import Path

# The ordinals and source-map evidence in the inventory describe these exact bytes.
INPUTS = {
    "editor": ("chunk-PN7KOLDJ.js", 1787, "fa1cfc7930fe3c0e2b4d95e6cb14ebde21068014cd92db303622509d9a0d455c"),
    "main": ("main.js", 1628, "226df77e1ed19405ba8bcdcf9172aa8b2050d25877e2fd472ebd3864f0cd33d9"),
}


def refresh(inventory: Path, bundle: Path, report: Path, output: Path) -> None:
    with inventory.open(newline="") as stream:
        rows = list(csv.DictReader(stream, delimiter="\t"))
    by_key = {(row["chunk"], int(row["ordinal"])): row for row in rows}
    expected = {(chunk, i) for chunk, (_, count, _) in INPUTS.items() for i in range(count)}
    if by_key.keys() != expected or len(rows) != len(expected):
        raise ValueError("source inventory has missing, extra or duplicate ordinals")
    for chunk, (filename, _, digest) in INPUTS.items():
        if hashlib.sha256((bundle / filename).read_bytes()).hexdigest() != digest:
            raise ValueError(f"{chunk}: input bytes changed; renew the source evidence")

    verdict = json.loads(report.read_text())
    if verdict["status"] != "accepted":
        raise ValueError("source inventory requires an accepted production layout")
    for row in rows:
        row["output_module"] = "" if row["origin"] == "module-syntax" else INPUTS[row["chunk"]][0]
        row["initializer_module"] = ""
    for move in verdict["moves"]:
        chunk = move["chunk"]
        if chunk not in INPUTS:
            continue
        source = INPUTS[chunk][0]
        if move["source"] != source:
            raise ValueError(f"{chunk}: unexpected move source {move['source']}")
        for ordinal in move["units"]:
            row = by_key[chunk, ordinal]
            if row["output_module"] != source:
                raise ValueError(f"{chunk}:{ordinal}: duplicate move or module syntax")
            row["output_module"] = move["target"]

    chunks = {filename: chunk for chunk, (filename, _, _) in INPUTS.items()}
    sites = [verdict["initializer"]] if "initializer" in verdict else verdict.get("initializers", [])
    for site in sites:
        if site["source"] not in chunks:
            continue
        row = by_key[chunks[site["source"]], site["unit"]]
        if row["initializer_module"] or row["output_module"] != site["source"] or row["binding"] != site["binding"]:
            raise ValueError(f"initializer does not identify a unique retained source binding: {site}")
        row["initializer_module"] = site["target"]

    with output.open("w", newline="") as stream:
        writer = csv.DictWriter(stream, fieldnames=list(rows[0]), delimiter="\t", lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in ("inventory", "bundle", "report", "output"):
        parser.add_argument(arg, type=Path)
    args = parser.parse_args()
    refresh(args.inventory, args.bundle, args.report, args.output)
