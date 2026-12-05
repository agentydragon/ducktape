"""Record the selector timings for the committed lockfile experiment."""

import hashlib
import json
import os
import subprocess
import time
from pathlib import Path

from devinfra.ci import bazel_ci


def lockfiles() -> dict[str, object]:
    workspace = Path("MODULE.bazel.lock")
    cache_home = Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache")
    cache = cache_home / "ducktape" / "bazel" / "MODULE.bazel.lock"
    tracked = (
        subprocess.run(
            ["git", "ls-files", "--error-unmatch", "MODULE.bazel.lock"], capture_output=True, check=False
        ).returncode
        == 0
    )
    return {
        "workspace_tracked": tracked,
        "workspace_bytes": workspace.stat().st_size if workspace.is_file() else None,
        "cache_bytes": cache.stat().st_size if cache.is_file() else None,
    }


def command_phase(args: list[str]) -> str:
    if args[:2] == ["bazel-diff", "generate-hashes"]:
        return "generate " + Path(args[-1]).name
    if args[:2] == ["bazel-diff", "get-impacted-targets"]:
        return "find affected"
    if args[:2] == ["bazel", "query"]:
        return Path(args[-1].removeprefix("--query_file=")).name
    if args[0] == "git" and "checkout" in args:
        return "git checkout"
    return " ".join(args[:2])


def main() -> int:
    original_run = bazel_ci._run
    original_capture = bazel_ci._capture
    original_select = bazel_ci._select_targets
    start = time.monotonic()

    def timed_run(args: list[str], **kwargs):
        phase = command_phase(args)
        if phase == "generate base.json":
            print("LOCKFILE_PROBE base inputs", json.dumps(lockfiles()), flush=True)
        before = time.monotonic()
        try:
            return original_run(args, **kwargs)
        finally:
            print(f"LOCKFILE_PROBE phase {phase} {time.monotonic() - before:.3f}", flush=True)

    def timed_capture(args: list[str]) -> str:
        before = time.monotonic()
        try:
            return original_capture(args)
        finally:
            print(f"LOCKFILE_PROBE phase {command_phase(args)} {time.monotonic() - before:.3f}", flush=True)

    def timed_select(path: Path):
        result = original_select(path)
        assert not result.full_sweep
        actual = Path(result.targets[0].split("=", 1)[1]).read_text().splitlines()
        checksum = hashlib.sha256("\n".join(sorted(actual)).encode()).hexdigest()
        print("LOCKFILE_PROBE build labels", len(actual), checksum, flush=True)
        return result

    print("LOCKFILE_PROBE entry inputs", json.dumps(lockfiles()), flush=True)
    bazel_ci._run = timed_run
    bazel_ci._capture = timed_capture
    bazel_ci._select_targets = timed_select
    try:
        return bazel_ci.main()
    finally:
        print(f"LOCKFILE_PROBE driver {time.monotonic() - start:.3f}", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
