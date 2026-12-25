"""Run Debundle as a Bazel action and retain the emitted tree and its verdict."""

import argparse
import json
import subprocess
from pathlib import Path


def source_aliases(roster: Path | None) -> dict[str, str]:
    aliases: dict[str, str] = {}
    if roster is not None:
        for row in roster.read_text(encoding="utf-8").splitlines():
            alias, _, path = row.partition("\t")
            if alias in aliases:
                raise ValueError(f"Duplicate source path {alias!r} in {roster}")
            aliases[alias] = path or alias
    return aliases


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--debundle", type=Path, required=True)
    parser.add_argument("--entry", type=Path, required=True)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--modules-root", type=Path, required=True)
    parser.add_argument("--modules-manifest", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--report", type=Path, required=True)
    parser.add_argument("--chunk", nargs=2, action="append", metavar=("ID", "PATH"), required=True)
    parser.add_argument("--source-aliases", type=Path)
    parser.add_argument("--deployment", type=Path)
    parser.add_argument("--host-promise", action="append", default=[])
    parser.add_argument("--host-module", action="append", default=[])
    parser.add_argument("--base-url")
    parser.add_argument("--graph-root", type=Path)
    parser.add_argument("--renames", choices=("on", "off"), required=True)
    parser.add_argument("--frame-map", action="store_true")
    parser.add_argument("--static-import-meta-resolve", action="store_true")
    goal = parser.add_mutually_exclusive_group()
    goal.add_argument("--placement-only", action="store_true")
    goal.add_argument("--equivalence-only", action="store_true")
    args = parser.parse_args()

    # A failed retry must not leave an earlier success verdict beside the output tree.
    args.report.unlink(missing_ok=True)
    command = [str(args.debundle), f"--renames={args.renames}"]
    if args.frame_map:
        command.append("--frame-map")
    if args.static_import_meta_resolve:
        command.append("--static-import-meta-resolve")
    if args.equivalence_only:
        command.append("--equivalence-only")
    elif args.placement_only:
        command.append("--placement-only")
    if args.deployment is not None:
        command.extend(["--deployment", str(args.deployment)])
    for promise in args.host_promise:
        command.extend(["--host-promise", promise])
    for specifier in args.host_module:
        command.extend(["--host-module", specifier])
    if args.base_url is not None:
        command.extend(["--base-url", args.base_url])
    if args.graph_root is not None:
        command.extend(["--graph-root", str(args.graph_root)])
    command.extend(["--spec-config", str(args.config), "--modules-root", str(args.modules_root)])
    command.extend(["--modules-manifest", str(args.modules_manifest)])
    aliases = source_aliases(args.source_aliases)
    for chunk, path in args.chunk:
        command.extend(["--chunk", f"{chunk}={aliases.get(path, path)}"])
    result = subprocess.run([*command, args.entry, args.out], stdout=subprocess.PIPE, check=False)
    if result.returncode != 0:
        raise RuntimeError(f"Debundle exited {result.returncode}\n{result.stdout.decode(errors='replace')}")
    verdict = json.loads(result.stdout)
    if verdict["status"] != "accepted":
        raise RuntimeError(f"Debundle exited {result.returncode} with verdict {verdict['status']!r}")
    entry = args.entry.relative_to(args.graph_root or args.entry.parent)
    if not (args.out / entry).is_file():
        raise RuntimeError(f"Debundle did not publish {entry}")
    args.report.write_bytes(result.stdout)


if __name__ == "__main__":
    main()
