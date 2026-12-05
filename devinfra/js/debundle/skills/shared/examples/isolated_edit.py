"""One reviewed module merge in a worker's input snapshot.

The adapter supplies the JSON stdout of ``snapshot create`` (or ``snapshot
verify`` after relocation), the chunk's configured module subdirectory, reviewed
paths relative to that subtree, the complete final nonentry import priority as a
JSON array, and a new evidence directory. ``modules merge`` accepts a per-chunk
modules root, not the app-level ``--tree-config`` option. Run this file with
``--help`` for its standalone arguments. It uses the copied engine and roots,
previews before applying, then explicitly regenerates analysis.
The launcher saves argv/cwd in *.started.json before execution; CLI invocation
JSON and *.result.json separately record the interpreted request and exit
status, with stdout/stderr alongside them. Adapter smoke tests remain separate.
"""

import argparse
import hashlib
import json
import subprocess
from pathlib import Path
from typing import NotRequired, TypedDict, cast


class Snapshot(TypedDict):
    directory: str
    engine: str
    runner: str
    graph: str
    spec_root: str
    graph_source_root: str
    graph_ownership_subset_root: NotRequired[str | None]
    graph_package_roots: dict[str, str]
    source_root: str
    tree_config: str
    modules: str
    regeneration_argv: list[str]


def recorded_run(argv: list[str], cwd: Path, evidence: Path) -> str:
    """Capture an attempted invocation and its actual result, including failures."""
    command = [argv[0], "--invocation-out", str(evidence.with_suffix(".invocation.json")), *argv[1:]]
    evidence.with_suffix(".started.json").write_text(json.dumps({"argv": command, "cwd": str(cwd)}) + "\n")
    result = subprocess.run(command, cwd=cwd, capture_output=True, text=True, check=False)
    evidence.with_suffix(".stdout").write_text(result.stdout)
    evidence.with_suffix(".stderr").write_text(result.stderr)
    evidence.with_suffix(".result.json").write_text(json.dumps({"exit_code": result.returncode}) + "\n")
    if result.returncode:
        raise RuntimeError(
            f"command exited {result.returncode}; see {evidence.with_suffix('.stderr')}\n{result.stderr}"
        )
    return result.stdout


def verify_worker_snapshot(snapshot: Snapshot, evidence: Path) -> Snapshot:
    """Record the baseline check and use the copied engine's verified paths."""
    cwd = Path(snapshot["directory"])
    report = recorded_run([snapshot["engine"], "snapshot", "verify", str(cwd)], cwd, evidence / "baseline")
    return cast(Snapshot, json.loads(report))


def graph_command(snapshot: Snapshot) -> list[str]:
    """Global relocation options, including every package root returned by the CLI."""
    argv = [
        snapshot["engine"],
        "--spec-root",
        snapshot["spec_root"],
        "--graph-source-root",
        snapshot["graph_source_root"],
    ]
    if (root := snapshot.get("graph_ownership_subset_root")) is not None:
        argv.extend(["--graph-ownership-subset-root", root])
    for name, root in snapshot["graph_package_roots"].items():
        argv.extend(["--graph-package-root", f"{name}={root}"])
    return argv


def module_yaml_path(modules: Path, name: str) -> Path:
    path = modules / name
    return path if name.endswith((".yaml", ".yml")) else Path(f"{path}.yaml")


def fingerprint(path: Path) -> str | None:
    return hashlib.sha256(path.read_bytes()).hexdigest() if path.is_file() else None


def merge_and_regenerate(
    snapshot: Snapshot,
    module_subdir: Path,
    sources: list[str],
    target: str,
    final_import_order: list[str],
    evidence: Path,
) -> None:
    """Apply one reviewed merge; another edit needs the newly generated graph."""
    evidence = evidence.resolve()
    evidence.mkdir(parents=True, exist_ok=False)
    import_order = evidence / "import_order.json"
    import_order.write_text(json.dumps(final_import_order, indent=2) + "\n")
    snapshot = verify_worker_snapshot(snapshot, evidence)
    cwd = Path(snapshot["directory"])
    modules = (Path(snapshot["modules"]) / module_subdir).resolve()
    modules.relative_to(Path(snapshot["modules"]).resolve())
    merge = [
        *graph_command(snapshot),
        "modules",
        "merge",
        "--graph",
        snapshot["graph"],
        "--modules",
        str(modules),
        "--source-root",
        snapshot["source_root"],
        "--format",
        "json",
        "--import-order",
        str(import_order),
        "--target",
        target,
    ]
    # Global capture options precede the command; source paths follow `--`.
    plan = [merge[0], "--print-invocation", *merge[1:], "--", *sources]
    (evidence / "apply.plan.json").write_text(subprocess.check_output(plan, cwd=cwd, text=True))
    reviewed_files = {module_yaml_path(modules, source) for source in sources} | {
        module_yaml_path(modules, target),
        Path(snapshot["tree_config"]),
    }
    before_preview = {str(path): fingerprint(path) for path in sorted(reviewed_files)}
    recorded_run([*merge, "--dry-run", "--", *sources], cwd, evidence / "preview")
    after_preview = {str(path): fingerprint(path) for path in sorted(reviewed_files)}
    preview_write_check = {
        "unchanged": before_preview == after_preview,
        "before": before_preview,
        "after": after_preview,
    }
    (evidence / "preview_write_check.json").write_text(json.dumps(preview_write_check, indent=2) + "\n")
    if before_preview != after_preview:
        raise RuntimeError("modules merge --dry-run changed a module file or tree config")
    recorded_run([*merge, "--", *sources], cwd, evidence / "apply")
    # The starting snapshot/graph now describes the pre-edit tree. Do not treat
    # `snapshot verify` on that edited tree as a post-edit acceptance check.
    recorded_run(snapshot["regeneration_argv"], cwd, evidence / "regenerate")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--snapshot-report", type=Path, required=True)
    parser.add_argument("--module-subdir", type=Path, required=True)
    parser.add_argument("--target", required=True)
    parser.add_argument(
        "--import-order",
        type=Path,
        required=True,
        help="JSON array containing the complete final nonentry module priority",
    )
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("sources", nargs="+")
    args = parser.parse_args()
    snapshot = cast(Snapshot, json.loads(args.snapshot_report.read_text()))
    final_import_order = json.loads(args.import_order.read_text())
    if not isinstance(final_import_order, list) or not all(isinstance(path, str) for path in final_import_order):
        parser.error("--import-order must be a JSON array of module paths")
    merge_and_regenerate(snapshot, args.module_subdir, args.sources, args.target, final_import_order, args.evidence)


if __name__ == "__main__":
    main()
