"""Replay a narrow Starlark edit alongside the required Bazel sweep.

Run on a disposable BuildBuddy runner at the exact candidate commit. The
first parent supplies the baseline, as in Bazel CI for PR merge commits.
"""

from __future__ import annotations

import json
import os
import subprocess
import tempfile
import time
from collections import defaultdict
from collections.abc import Iterable
from pathlib import Path, PurePosixPath

_LEAN = "devinfra/js/debundle/lean"
_LAUNCHER = f"{_LEAN}/splitter_launcher.bzl"
_NEIGHBOR_EXTENSIONS = {".lean", ".md", ".mjs", ".sh"}
_GRAPH_QUERY = "//...:all-targets union buildfiles(//...:all-targets)"


def eligible(paths: list[str]) -> bool:
    return _LAUNCHER in paths and all(
        path == _LAUNCHER
        or (
            path.startswith(f"{_LEAN}/")
            and (
                PurePosixPath(path).name in {"BUILD", "BUILD.bazel"}
                or PurePosixPath(path).suffix in _NEIGHBOR_EXTENSIONS
            )
        )
        for path in paths
    )


def _package(label: str) -> str:
    return label.split(":", 1)[0]


class Graph:
    def __init__(self, rows: Iterable[str]) -> None:
        self.buildfiles: dict[str, str] = {}
        self.launcher_packages: set[str] = set()
        self.targets_by_package: defaultdict[str, set[str]] = defaultdict(set)
        self.dependents: defaultdict[str, set[str]] = defaultdict(set)
        self.rules: set[str] = set()
        self.manual: set[str] = set()
        self.generators: dict[str, str] = {}
        launcher_label = f"//{_LEAN}:splitter_launcher.bzl"

        for row in rows:
            target = json.loads(row)
            if rule := target.get("rule"):
                label = rule["name"]
                if not label.startswith("//"):
                    continue
                self.targets_by_package[_package(label)].add(label)
                self.rules.add(label)
                for dependency in rule.get("ruleInput", []):
                    self.dependents[dependency].add(label)
                if any(
                    attr["name"] == "tags" and "manual" in attr.get("stringListValue", []) for attr in rule["attribute"]
                ):
                    self.manual.add(label)
            elif generated := target.get("generatedFile"):
                label = generated["name"]
                if label.startswith("//"):
                    generator = generated["generatingRule"]
                    self.targets_by_package[_package(label)].add(label)
                    self.generators[label] = generator
                    self.dependents[generator].add(label)
            elif source := target.get("sourceFile"):
                # buildfiles() also emits placeholder source entries. The package
                # error field distinguishes Bazel's evaluated BUILD file.
                label = source["name"]
                if label.startswith("//") and "packageContainsErrors" in source:
                    if source["packageContainsErrors"] or label.split(":", 1)[1] not in {"BUILD", "BUILD.bazel"}:
                        raise ValueError(f"Invalid BUILD record from Bazel query: {label}")
                    package = _package(label)
                    self.buildfiles[package] = label
                    if launcher_label in source.get("subinclude", []):
                        self.launcher_packages.add(package)

        missing_packages = self.targets_by_package.keys() - self.buildfiles.keys()
        if missing_packages:
            raise ValueError(f"Bazel query omitted BUILD records for {sorted(missing_packages)[:10]}")
        self.manual.update(label for label, generator in self.generators.items() if generator in self.manual)

    def affected(self, paths: list[str]) -> set[str]:
        if not self.launcher_packages:
            raise ValueError("Bazel query found no packages loading the splitter launcher")
        seeds = {label for package in self.launcher_packages for label in self.targets_by_package[package]}
        for path in paths:
            file = PurePosixPath(path)
            for parent in file.parents:
                package = "//" if parent == PurePosixPath(".") else f"//{parent}"
                if package not in self.buildfiles:
                    continue
                label = f"{package}:{file.relative_to(parent)}"
                seeds.add(label)
                if self.buildfiles[package] == label:
                    seeds.update(self.targets_by_package[package])
                break

        affected = set(seeds)
        pending = list(seeds)
        while pending:
            for dependent in self.dependents.get(pending.pop(), ()):
                if dependent not in affected:
                    affected.add(dependent)
                    pending.append(dependent)
        return affected


def _git(*args: str) -> str:
    return subprocess.check_output(["git", *args], text=True).strip()


def _query_graph(path: Path, phase: str) -> Graph:
    started = time.monotonic()
    with path.open("w") as output:
        subprocess.run(
            ["bazel", "query", "--order_output=no", "--output=streamed_jsonproto", _GRAPH_QUERY],
            check=True,
            stdout=output,
        )
    print(f"shadow {phase}_query_seconds={time.monotonic() - started:.2f}", flush=True)
    with path.open() as rows:
        return Graph(rows)


def main() -> int:
    candidate = _git("rev-parse", "HEAD")
    if candidate != os.environ["SHADOW_CANDIDATE"]:
        raise ValueError(f"BuildBuddy checked out {candidate}, expected {os.environ['SHADOW_CANDIDATE']}")
    _git("fetch", "--depth=2", "--no-tags", "origin", candidate)
    base = _git("rev-parse", f"{candidate}^1")
    paths = _git("diff", "--no-renames", "--name-only", "-z", base, candidate).rstrip("\0").split("\0")
    print(f"shadow base={base} candidate={candidate} paths={json.dumps(paths)}", flush=True)
    if not eligible(paths):
        print("shadow skipped: change is outside the Debundle launcher pilot", flush=True)
        return 0

    with tempfile.TemporaryDirectory(prefix="debundle-starlark-shadow-") as work:
        temp = Path(work)
        graph_file = temp / "graph.ndjson"
        started = time.monotonic()
        _git("checkout", "--quiet", "--detach", base)
        try:
            base_graph = _query_graph(graph_file, "base")
            base_affected = base_graph.affected(paths)
            print(f"shadow base_loading_packages={json.dumps(sorted(base_graph.launcher_packages))}", flush=True)
            del base_graph
        finally:
            _git("checkout", "--quiet", "--detach", candidate)
        candidate_graph = _query_graph(graph_file, "candidate")
        affected = base_affected | candidate_graph.affected(paths)
        print(f"shadow candidate_loading_packages={json.dumps(sorted(candidate_graph.launcher_packages))}", flush=True)
        targets = (affected & (candidate_graph.rules | candidate_graph.generators.keys())) - candidate_graph.manual
        if not targets:
            raise ValueError("No targets selected for an eligible Starlark change")

        target_file = temp / "targets.txt"
        target_file.write_text("".join(f"{label}\n" for label in sorted(targets)))
        rules = " ".join(json.dumps(label, ensure_ascii=False) for label in sorted(targets & candidate_graph.rules))
        test_query = temp / "tests.query"
        test_query.write_text(f"tests(set({rules}))\n")
        tests = subprocess.check_output(["bazel", "query", f"--query_file={test_query}"], text=True).splitlines()
        print(f"shadow selector_seconds={time.monotonic() - started:.2f} builds={len(targets)} tests={len(tests)}")
        for label in sorted(targets):
            print(f"shadow build_label {label}")
        for label in sorted(tests):
            print(f"shadow test_label {label}")
        print("shadow selection complete", flush=True)
        del candidate_graph

        commands = ("test", "build") if tests else ("build",)
        for role in commands:
            invocation_id = os.environ[f"{role.upper()}_INVOCATION_ID"]
            print(f"shadow {role}_invocation=https://app.buildbuddy.io/invocation/{invocation_id}", flush=True)
            phase_started = time.monotonic()
            result = subprocess.run(
                [
                    "bazel",
                    role,
                    f"--invocation_id={invocation_id}",
                    "--keep_going",
                    "--config=rbe",
                    "--config=ci",
                    f"--remote_default_exec_properties=container-image=docker://{os.environ['RBE_CONTAINER_IMAGE']}",
                    f"--target_pattern_file={target_file}",
                ],
                check=False,
            )
            print(f"shadow {role}_seconds={time.monotonic() - phase_started:.2f} exit={result.returncode}", flush=True)
            if result.returncode and (role, result.returncode) != ("test", 4):
                return result.returncode
        print(f"shadow selector_and_build_seconds={time.monotonic() - started:.2f}", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
