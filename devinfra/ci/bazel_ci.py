#!/usr/bin/env python3
"""Run the repository's Bazel CI test and build gate.

This file is executed by ``bb remote --script`` on a BuildBuddy runner VM.  It
does not inherit the GitHub Actions environment, so values needed to identify
the source revision and BuildBuddy invocations are forwarded explicitly by the
workflow.
"""

from __future__ import annotations

import fnmatch
import json
import logging
import os
import re
import subprocess
import tempfile
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path

logger = logging.getLogger(__name__)

# The visual review marks a screenshot unstable when these runs disagree. Three runs catch a race that
# fires one time in five about half the time; the weekly visual-determinism sweep looks for rarer ones.
EDITED_VISUAL_TEST_RUNS = 3


def _read_json_lockfile(path: Path, *, description: str) -> bytes | None:
    """Read a lockfile if it is readable JSON, without interpreting Bazel's schema."""
    try:
        contents = path.read_bytes()
    except FileNotFoundError:
        return None
    except (OSError, ValueError) as exc:
        logger.warning("Could not read %s Bazel module lockfile %s: %s", description, path, exc)
        return None

    try:
        json.loads(contents)
    except (ValueError, RecursionError) as exc:
        logger.warning("Ignoring invalid JSON in %s Bazel module lockfile %s: %s", description, path, exc)
        return None
    return contents


def _atomic_write(path: Path, contents: bytes) -> None:
    """Write through a temporary sibling directory so replacement is atomic."""
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".bazel-module-lock-", dir=path.parent) as temp_dir:
        temporary_path = Path(temp_dir) / path.name
        temporary_path.write_bytes(contents)
        temporary_path.replace(path)


@contextmanager
def _module_lockfile_cache() -> Iterator[None]:
    """Restore and persist Bazel's disposable module-resolution lockfile cache."""
    workspace_lockfile = Path.cwd() / "MODULE.bazel.lock"
    cache_home = os.environ.get("XDG_CACHE_HOME")
    if cache_home:
        cache_root: Path | None = Path(cache_home)
    else:
        try:
            cache_root = Path.home() / ".cache"
        except (OSError, RuntimeError) as exc:
            logger.warning("Could not locate Bazel module lockfile cache: %s", exc)
            cache_root = None
    cache_lockfile = cache_root / "ducktape" / "bazel" / "MODULE.bazel.lock" if cache_root is not None else None

    if cache_lockfile is not None and not workspace_lockfile.exists():
        cached_contents = _read_json_lockfile(cache_lockfile, description="cached")
        if cached_contents is not None:
            try:
                _atomic_write(workspace_lockfile, cached_contents)
            except (OSError, ValueError) as exc:
                logger.warning("Could not restore cached Bazel module lockfile %s: %s", cache_lockfile, exc)

    try:
        yield
    finally:
        if cache_lockfile is not None:
            workspace_contents = _read_json_lockfile(workspace_lockfile, description="workspace")
            if workspace_contents is not None:
                try:
                    _atomic_write(cache_lockfile, workspace_contents)
                except (OSError, ValueError) as exc:
                    logger.warning("Could not save Bazel module lockfile cache %s: %s", cache_lockfile, exc)


def _run(args: list[str], *, check: bool = True) -> subprocess.CompletedProcess[str]:
    """Run a command with its output connected to the CI log."""
    return subprocess.run(args, check=check, text=True)


def _capture(args: list[str]) -> str:
    """Run a command, preserving stderr in the CI log and returning stdout."""
    return subprocess.run(args, check=True, stdout=subprocess.PIPE, text=True).stdout


def _git_output(*args: str) -> str:
    return _capture(["git", *args]).strip()


def _changed_files(base: str, head: str) -> list[tuple[str, str]]:
    # Report a rename as deletion + addition so a renamed-away manifest still forces
    # a sweep. NUL delimiters avoid Git path quoting and preserve embedded newlines.
    raw = subprocess.check_output(["git", "diff", "--name-status", "--no-renames", "-z", base, head, "--"])
    fields = os.fsdecode(raw).split("\0")[:-1]
    return list(zip(fields[::2], fields[1::2], strict=True))


def graph_wide_change_reason(paths: list[str]) -> str | None:
    """Return the first reason a changed path requires a graph-wide sweep."""
    exact_paths = {
        # keep-sorted start
        ".bazelignore",
        ".bazelrc",
        ".bazelversion",
        ".github/workflows/bazel-ci.yml",
        ".github/workflows/ci.yml",
        "devinfra/ci/bazel_ci.py",
        # keep-sorted end
    }
    manifest_basenames = {
        # keep-sorted start
        "Cargo.lock",
        "Cargo.toml",
        "MODULE.bazel",
        "MODULE.bazel.lock",
        "Pipfile.lock",
        "WORKSPACE",
        "WORKSPACE.bazel",
        "WORKSPACE.bzlmod",
        "WORKSPACE.bzlmod.lock",
        "go.mod",
        "go.sum",
        "package.json",
        "pnpm-lock.yaml",
        "poetry.lock",
        "pyproject.toml",
        "uv.lock",
        # keep-sorted end
    }

    for path in paths:
        basename = Path(path).name
        if path in exact_paths or basename in manifest_basenames or basename.endswith(".MODULE.bazel"):
            return path
        if fnmatch.fnmatch(path, "*.bzl"):
            # Keep this fallback for the gaps in debug/bazel_diff_starlark.md.
            return path
        if basename.startswith("requirements") and basename.endswith(".txt"):
            return path
    return None


def _quote_labels(path: Path) -> str:
    """Format labels as literals in a Bazel ``set()`` expression."""
    labels = [line for line in path.read_text().splitlines() if line]
    return " ".join(f'"{label}"' for label in labels)


def _source_label(path: str) -> str | None:
    """Name a checked-out file by its label, or return None outside any Bazel package."""
    for directory in Path(path).parents:
        if any((directory / name).is_file() for name in ("BUILD.bazel", "BUILD")):
            package = "" if directory == Path() else str(directory)
            return f"//{package}:{Path(path).relative_to(directory)}"
    return None


def _edited_visual_tests(changes: list[tuple[str, str]], temp_dir: Path) -> list[str]:
    """Find `visual` tests that use a changed file of their own package."""
    labels = [label for status, path in changes if status != "D" and (label := _source_label(path)) is not None]
    if not labels:
        return []
    packages = sorted({label.partition(":")[0] for label in labels})
    universe = " ".join(f'"{package}:all"' for package in packages)
    files = " ".join(f'"{package}:*"' for package in packages)
    # Filter the packages' own files: naming one that no BUILD file mentions would be a query error.
    changed = "|".join(re.escape(label) for label in labels)
    query = temp_dir / "edited-visual-query.txt"
    query.write_text(
        f'attr(tags, "\\bvisual\\b", tests(rdeps(set({universe}), filter("^({changed})$", set({files})))))\n'
    )
    return _capture(["bazel", "query", f"--query_file={query}"]).splitlines()


def _probe(stage: str) -> None:
    """Record runner state, while keeping the probe best-effort."""
    _run(["python3", "devinfra/buildbuddy/ci/runner_probe.py", "snapshot", stage], check=False)


def _finalize_probe(selection_snapshot: Path | None = None) -> None:
    args = ["python3", "devinfra/buildbuddy/ci/runner_probe.py", "finalize", "--upload"]
    if selection_snapshot is not None:
        args.extend(["--selected-test-labels", str(selection_snapshot)])
    _run(args, check=False)


def _announce_bazel_command(role: str) -> None:
    """Mark a Bazel command for profile analysis without exposing its invocation ID."""
    print(f"CI_BAZEL_COMMAND role={role}", flush=True)


def _rbe_flags() -> list[str]:
    flags = ["--config=rbe", "--config=ci"]
    if os.environ.get("GITHUB_EVENT_NAME") == "push":
        # Only non-PR workflow pushes should enter BuildBuddy's mainline target
        # tracker. PR and hosted-script invocations must remain untracked.
        flags.extend(["--build_metadata=ROLE=CI", "--build_metadata=DISABLE_TARGET_TRACKING=false"])
    flags.append("--remote_default_exec_properties=container-image=docker://" + os.environ["RBE_CONTAINER_IMAGE"])
    return flags


def _run_bazel(
    command: str, *, role: str, targets: list[str], flags: list[str] | None = None, check: bool = True
) -> subprocess.CompletedProcess[str]:
    """Run one named CI phase with its common Bazel flags."""
    _announce_bazel_command(role)
    return _run(
        [
            "bazel",
            command,
            f"--invocation_id={os.environ[f'{role.upper()}_INVOCATION_ID']}",
            "--keep_going",
            *_rbe_flags(),
            *(flags or []),
            *targets,
        ],
        check=check,
    )


@dataclass(frozen=True)
class TargetSelection:
    full_sweep: bool
    targets: list[str]
    test_query: Path
    source_sha: str
    edited_visual_tests: list[str] = field(default_factory=list)
    base_sha: str | None = None
    pr_head_sha: str | None = None
    event_base_sha: str | None = None
    merge_sha: str | None = None


def _select_targets(temp_dir: Path) -> TargetSelection:
    """Select full or bazel-diff affected targets and write the test query."""
    test_query = temp_dir / "test-query.txt"
    pr_head_sha = os.environ.get("PR_HEAD_SHA", "")
    if not pr_head_sha:
        test_query.write_text("tests(//...)\n")
        return TargetSelection(
            full_sweep=True, targets=["//..."], test_query=test_query, source_sha=_git_output("rev-parse", "HEAD")
        )

    head_sha = _git_output("rev-parse", "HEAD")
    _run(["git", "fetch", "--depth=2", "--no-tags", "origin", head_sha])
    try:
        base = _git_output("rev-parse", f"{head_sha}^1")
        pr_head = _git_output("rev-parse", f"{head_sha}^2")
    except subprocess.CalledProcessError:
        print("::error::pull_request CI expected github.sha to be a two-parent synthetic merge commit")
        raise SystemExit(1) from None

    if pr_head != pr_head_sha:
        print(f"::error::synthetic merge head parent ({pr_head}) != trusted PR head ({pr_head_sha})")
        raise SystemExit(1)
    event_base = os.environ.get("PR_BASE_SHA", "")
    if event_base and base != event_base:
        print(
            f"::notice::base advanced since the PR event (event base {event_base} -> merge base {base}); "
            "diffing against the merge's base parent, which is correct"
        )
    print(f"before-revision: {base}")
    print(f"pr-head:         {pr_head}")
    print(f"merge:           {head_sha}")

    changes = _changed_files(base, head_sha)
    reason = graph_wide_change_reason([path for _, path in changes])
    if reason is not None:
        print(f"graph-wide change: {reason}")
        test_query.write_text("tests(//...)\n")
        return TargetSelection(
            full_sweep=True,
            targets=["//..."],
            test_query=test_query,
            source_sha=head_sha,
            edited_visual_tests=_edited_visual_tests(changes, temp_dir),
            base_sha=base,
            pr_head_sha=pr_head,
            event_base_sha=event_base or None,
            merge_sha=head_sha,
        )

    cache_dir = temp_dir / "bd-cache"
    cache_dir.mkdir()
    selector_bazelrc = cache_dir / "bazel-diff.bazelrc"
    # Bazel 9.3.3 strips bytes from mod's streamed protobuf when color is disabled on a pipe.
    selector_bazelrc.write_text("mod --color=yes\n")
    base_hashes = cache_dir / "base.json"
    head_hashes = cache_dir / "head.json"
    affected_raw = temp_dir / "affected-raw.txt"
    affected_query = temp_dir / "affected-query.txt"
    affected = temp_dir / "affected.txt"

    # Cross-run base-hash caching was evaluated and deferred; see
    # debug/bazel_diff_base_hash_cache.md for measurements and revisit conditions.
    # Base/head queries share warm Bazel state: time the whole driver, not just base.
    # Query flattens scalar select() values; fingerprint the raw attributes too.
    # Remaining omissions are documented in debug/bazel_diff_starlark.md.
    # Full hash generation fingerprints module repositories through `bazel mod`. A failing module extension makes
    # bazel-diff bisect those calls (37 Bazel commands per pass instead of 6); see debug/bazel_diff_selection_latency.md.
    hash_command = [
        "bazel-diff",
        "generate-hashes",
        # There is no WORKSPACE, so `//external` does not exist. Without this, bazel-diff queries it, fails with
        # "no such package 'external'" and retries without it, twice per run.
        "--excludeExternalTargets",
        "--bazelCommandOptions=--proto:include_synthetic_attribute_hash",
        f"--bazelStartupOptions=--bazelrc={selector_bazelrc}",
        "-w",
        str(Path.cwd()),
        "-b",
        "bazel",
    ]
    # For edits to existing sources, let bazel-diff reuse this run's base query.
    # It independently rejects e.g. edits to module inputs and symlink changes.
    # Additions, deletions, renames and other file types keep the two full queries.
    source_suffixes = (".go", ".lean", ".md", ".py", ".ts", ".tsx")
    derive = bool(changes) and all(status == "M" and path.endswith(source_suffixes) for status, path in changes)
    if derive:
        hash_command.append("--partialGraph")
    _run(["git", "-c", "advice.detachedHead=false", "checkout", "--quiet", "--force", base])
    _run([*hash_command, str(base_hashes)])
    _run(["git", "-c", "advice.detachedHead=false", "checkout", "--quiet", "--force", head_sha])
    if derive:
        hash_command.extend(["--baseHashes", str(base_hashes)])
    _run([*hash_command, str(head_hashes)])
    affected_raw.write_text(
        _capture(
            [
                "bazel-diff",
                "get-impacted-targets",
                "-w",
                str(Path.cwd()),
                "-sh",
                str(base_hashes),
                "-fh",
                str(head_hashes),
            ]
        )
    )
    raw_labels = _quote_labels(affected_raw)
    # bazel-diff also reports generated files. `tags` is a rule attribute, so drop each generated
    # file whose generating rule is `manual`; other outputs stay, including non-default ones.
    affected_query.write_text(
        f"let raw = set({raw_labels}) in\n"
        'let generated = kind("generated file", $raw) in\n'
        '$raw except kind("source file", $raw) except attr("tags", "manual", $raw)\n'
        'except rdeps($generated, attr("tags", "manual", deps($generated, 1)), 1)\n'
    )
    affected.write_text(_capture(["bazel", "query", f"--query_file={affected_query}"]))

    target_count = len(affected.read_text().splitlines())
    print(f"affected targets: {target_count}")
    if target_count == 0:
        print("No targets affected by this PR — skipping test/build.")
        raise SystemExit(0)

    labels = _quote_labels(affected)
    test_query.write_text(f"tests(set({labels}))\n")
    return TargetSelection(
        full_sweep=False,
        targets=[f"--target_pattern_file={affected}"],
        test_query=test_query,
        source_sha=head_sha,
        edited_visual_tests=_edited_visual_tests(changes, temp_dir),
        base_sha=base,
        pr_head_sha=pr_head,
        event_base_sha=event_base or None,
        merge_sha=head_sha,
    )


def _write_selected_test_labels(path: Path, labels: list[str], selection: TargetSelection) -> None:
    """Write only selected labels and source/workflow identity; never dump runner environment."""
    record = {
        "schema": "ducktape.bazel_ci_selected_test_labels.v1",
        "selection": {
            "stage": "bazel-query-before-runtime-tag-filter",
            "full_sweep": selection.full_sweep,
            "labels": labels,
        },
        "source": {
            "commit_sha": selection.source_sha,
            "base_sha": selection.base_sha,
            "merge_sha": selection.merge_sha,
            "pr_head_sha": selection.pr_head_sha,
            "event_base_sha": selection.event_base_sha,
        },
        "workflow": {
            "name": "Bazel CI",
            "event_name": os.environ.get("GITHUB_EVENT_NAME"),
            "test_invocation_id": os.environ.get("TEST_INVOCATION_ID"),
            "build_invocation_id": os.environ.get("BUILD_INVOCATION_ID"),
        },
    }
    path.write_text(json.dumps(record, sort_keys=True, indent=2) + "\n")


def main() -> int:
    """Run selection, race-enabled tests and normal builds, then finalize runner diagnostics."""
    with _module_lockfile_cache(), tempfile.TemporaryDirectory(prefix="ducktape-bazel-ci-") as temp_path:
        temp_dir = Path(temp_path)
        selection_snapshot: Path | None = None
        try:
            selection = _select_targets(temp_dir)
            test_labels = _capture(["bazel", "query", f"--query_file={selection.test_query}"]).splitlines()
            test_target_count = len(test_labels)
            selection_snapshot = temp_dir / "selected-test-labels.json"
            try:
                _write_selected_test_labels(selection_snapshot, test_labels, selection)
            except OSError as exc:
                logger.warning("Could not write selected-test label snapshot; continuing without it: %s", exc)
                selection_snapshot = None
            print(f"test targets in scope: {test_target_count}")

            _probe("before-test")
            test_rc = 0
            if test_target_count == 0:
                print("No test targets in scope -- skipping bazel test.")
            else:
                for label in selection.edited_visual_tests:
                    print(f"repeating edited visual test {EDITED_VISUAL_TEST_RUNS} times: {label}")
                test_rc = _run_bazel(
                    "test",
                    role="test",
                    targets=selection.targets,
                    flags=[
                        f"--runs_per_test=^{re.escape(label)}$@{EDITED_VISUAL_TEST_RUNS}"
                        for label in selection.edited_visual_tests
                    ],
                    check=False,
                ).returncode
                if test_rc == 4 and not selection.full_sweep:
                    print("No runnable tests after tag filtering in the affected set; continuing to build.")
                    test_rc = 0
                if test_rc in {1, 3} and os.environ.get("GITHUB_EVENT_NAME") == "push":
                    # Bazel build/test failures can leave publication inputs unbuilt. Expose completed outputs
                    # from the normal build, but keep the original test-phase failure as the CI verdict.
                    print(
                        f"Push Bazel test phase failed (exit status {test_rc}). "
                        "Building publication inputs before returning the failure.",
                        flush=True,
                    )
                elif test_rc != 0:
                    return test_rc
                _probe("after-test")

            _run_bazel("build", role="build", targets=selection.targets, check=test_rc == 0)
            _probe("after-build")
            return test_rc
        finally:
            _finalize_probe(selection_snapshot)


if __name__ == "__main__":
    raise SystemExit(main())
