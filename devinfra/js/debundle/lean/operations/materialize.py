"""Run Operations as a Bazel action and retain the emitted tree and its verdict."""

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
    parser.add_argument("--operations", type=Path, required=True)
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
    parser.add_argument("--renames", choices=("on", "off"), required=True)
    parser.add_argument("--frame-map", action="store_true")
    parser.add_argument("--browser-empty-import-map", action="store_true")
    parser.add_argument("--keep-going", action="store_true")
    parser.add_argument("--placement-only", action="store_true")
    args = parser.parse_args()

    # A failed retry must not leave an earlier success verdict beside the output tree.
    args.report.unlink(missing_ok=True)
    command = [str(args.operations), f"--renames={args.renames}"]
    if args.frame_map:
        command.append("--frame-map")
    if args.browser_empty_import_map:
        command.append("--browser-empty-import-map")
    if args.placement_only:
        command.append("--placement-only")
    if args.keep_going:
        command.append("--keep-going")
    if args.deployment is not None:
        command.extend(["--deployment", str(args.deployment)])
    for promise in args.host_promise:
        command.extend(["--host-promise", promise])
    command.extend(["--spec-config", str(args.config), "--modules-root", str(args.modules_root)])
    command.extend(["--modules-manifest", str(args.modules_manifest)])
    aliases = source_aliases(args.source_aliases)
    for chunk, path in args.chunk:
        command.extend(["--chunk", f"{chunk}={aliases.get(path, path)}"])
    result = subprocess.run([*command, args.entry, args.out], stdout=subprocess.PIPE, check=False)
    statuses = {0: "accepted"}
    if args.keep_going:
        statuses[2] = "partial"
    expected_status = statuses.get(result.returncode)
    if expected_status is None:
        raise RuntimeError(f"Operations exited {result.returncode}\n{result.stdout.decode(errors='replace')}")
    verdict = json.loads(result.stdout)
    if verdict["status"] != expected_status:
        raise RuntimeError(f"Operations exited {result.returncode} with verdict {verdict['status']!r}")
    if not (args.out / args.entry.name).is_file():
        raise RuntimeError(f"Operations did not publish {args.entry.name}")
    args.report.write_bytes(result.stdout)


if __name__ == "__main__":
    main()
