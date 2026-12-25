"""Load the release roster and fetch assets from the build that produced them.

The registries keep each target and released filename. BES supplies the output
path; its basename must match that filename, which is part of the pin URL
contract. Only the target's default, non-aspect output is an asset.
"""

from __future__ import annotations

import argparse
import dataclasses
import hashlib
import json
import tempfile
from collections.abc import Iterable, Mapping
from pathlib import Path

from devinfra.buildbuddy import cli
from devinfra.buildbuddy.ci.bes import Output, merge, read
from skills.skills_registry import parse_skills


@dataclasses.dataclass(frozen=True)
class Release:
    """A release and its ordered (Bazel target, published filename) pairs."""

    pkg: str
    assets: tuple[tuple[str, str], ...]
    tests: str = ""

    def as_matrix_row(self) -> dict[str, str]:
        return {"pkg": self.pkg, "targets": " ".join(target for target, _ in self.assets), "tests": self.tests}


def load_releases(artifact_targets: Path, skills_registry: Path) -> list[Release]:
    """Every release row, from the two SSOT files release.yml has always read."""
    return parse_releases(artifact_targets.read_text(), skills_registry.read_text())


def parse_releases(artifact_targets_json: str, skills_registry_json: str) -> list[Release]:
    """Parse the release roster for one source revision."""
    doc = json.loads(artifact_targets_json)
    pins = doc["pins"]
    rows = [
        Release(pkg=name, assets=tuple((pin["target"], pin["filename"]) for pin in owned), tests=entry.get("tests", ""))
        for name, entry in doc["releases"].items()
        if (owned := [pin for pin in pins.values() if pin["release"] == name])
    ]
    # One release per deployable skill; skills/skills_registry.json is the SSOT.
    # Their `<name>_frontmatter_test` already runs in bazel-ci, so tests stays empty.
    skills = parse_skills(skills_registry_json)
    rows.extend(Release(pkg=skill.pkg, assets=((skill.target, skill.filename),)) for skill in skills)
    return rows


def resolve_asset_output(by_label: Mapping[str, list[Output]], target: str, filename: str) -> Output:
    """Return the invocation-reported default output, checking its basename."""
    candidates = sorted(
        {output for output in by_label.get(target, []) if not output.aspect and output.output_group == "default"},
        key=lambda output: output.path,
    )
    if not candidates:
        raise ValueError(f"{target}: not reported by the build")
    if len(candidates) > 1:
        paths = ", ".join(output.path for output in candidates)
        raise ValueError(
            f"{target}: reports {len(candidates)} default outputs ({paths}); an artifact target must publish one"
        )
    artifact = candidates[0]
    if (built := Path(artifact.path).name) != filename:
        raise ValueError(f"{target} built {built!r} but the registry says filename={filename!r}")
    return artifact


def fetch_assets(invocation_ids: list[str], assets: Iterable[tuple[str, str]]) -> list[Path]:
    """Fetch exactly the named outputs, in roster order, from their producing invocations."""
    exports = {identifier: read(identifier) for identifier in invocation_ids}
    merged = merge(exports.values())
    if merged is None:
        raise ValueError("--invocations is empty; the build step must expose its bazel_invocation_ids")
    by_label = merged.by_label()
    outputs = [resolve_asset_output(by_label, target, filename) for target, filename in assets]
    if not outputs:
        return []

    source: dict[Output, str] = {}
    for identifier, invocation in exports.items():
        for output in invocation.outputs:
            source.setdefault(output, identifier)

    # Stamped and unstamped builds can report identical paths. Never let files
    # from an earlier step satisfy a missing download. The caller needs the
    # files until the job ends, including after this process exits.
    Path("bb-out").mkdir(exist_ok=True)
    root = Path(tempfile.mkdtemp(dir="bb-out"))
    paths = [root / str(i) / Path(output.path).name for i, output in enumerate(outputs)]
    manifest = [
        {"uri": output.uri, "destination": str(path), "invocation_id": source[output]}
        for path, output in zip(paths, outputs, strict=True)
    ]
    with tempfile.TemporaryDirectory() as directory:
        request = Path(directory) / "manifest.json"
        request.write_text(json.dumps(manifest))
        try:
            cli.run("blob", "download", "--manifest", str(request))
        except cli.CLIError as error:
            raise ValueError(f"failed to download {len(outputs)} artifacts: {error}") from error

    for path, output in zip(paths, outputs, strict=True):
        if not path.is_file():
            raise ValueError(f"artifact download completed without creating {path} for {output.label}")
        with path.open("rb") as stream:
            if hashlib.file_digest(stream, "sha256").hexdigest() != output.digest:
                raise ValueError(f"{output.label}: {path} does not match the build digest")
    return paths


@dataclasses.dataclass(frozen=True)
class _NixWheelInputs:
    releases: list[str]
    assets: dict[str, tuple[str, str]]

    @classmethod
    def load(cls, artifact_targets: Path) -> _NixWheelInputs:
        doc = json.loads(artifact_targets.read_text())
        gated = {name: release.get("nixPackage", False) for name, release in doc["releases"].items()}
        return cls(
            releases=[name for name, enabled in gated.items() if enabled],
            assets={
                name: (pin["target"], pin["filename"]) for name, pin in doc["pins"].items() if gated[pin["release"]]
            },
        )


NIX_COMPOSITION_CHECKS = ("rugged-desktop-applications",)


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    common = argparse.ArgumentParser(add_help=False)
    common.add_argument("--artifact-targets", type=Path, default=Path("devinfra/ci/artifact_targets.json"))
    commands.add_parser("nix-wheel-inputs", parents=[common], help="print Bazel targets and Nix checks as step outputs")
    fetch = argparse.ArgumentParser(parents=[common], add_help=False)
    fetch.add_argument("--invocations", required=True, help="comma-separated build invocation IDs")
    commands.add_parser("fetch-nix-overrides", parents=[fetch], help="print a JSON map of pins to absolute paths")
    release = commands.add_parser("fetch-release", parents=[fetch], help="print one path per asset in release order")
    release.add_argument("--release", required=True, help="package name from the release matrix")
    release.add_argument("--skills-registry", type=Path, default=Path("skills/skills_registry.json"))
    args = parser.parse_args(argv)

    if args.command == "nix-wheel-inputs":
        inputs = _NixWheelInputs.load(args.artifact_targets)
        print("bazel_targets=" + " ".join(target for target, _ in inputs.assets.values()))
        checks = [f".#checks.x86_64-linux.artifact-{name}" for name in inputs.releases]
        checks.extend(f".#checks.x86_64-linux.{name}" for name in NIX_COMPOSITION_CHECKS)
        print("nix_checks=" + " ".join(checks))
        return

    ids = [identifier.strip() for identifier in args.invocations.split(",") if identifier.strip()]
    try:
        if args.command == "fetch-nix-overrides":
            pins = _NixWheelInputs.load(args.artifact_targets).assets
            paths = fetch_assets(ids, pins.values())
            print(
                json.dumps({name: str(path.resolve()) for name, path in zip(pins, paths, strict=True)}, sort_keys=True)
            )
        else:
            roster = load_releases(args.artifact_targets, args.skills_registry)
            matches = [r for r in roster if r.pkg == args.release]
            if len(matches) != 1:
                raise ValueError(f"expected one release named {args.release!r}, found {len(matches)}")
            (row,) = matches
            for path in fetch_assets(ids, row.assets):
                print(path)
    except ValueError as error:
        raise SystemExit(str(error)) from error


if __name__ == "__main__":
    main()
