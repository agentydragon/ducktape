"""Load the release roster and resolve asset paths from the build that produced them.

The registries keep each target and released filename. BES supplies the output
path; its basename must match that filename, which is part of the pin URL
contract. Only the target's default, non-aspect output is an asset.
"""

from __future__ import annotations

import argparse
import dataclasses
import json
from collections.abc import Mapping
from pathlib import Path

from devinfra.bazel.workspace import BazelLabel
from devinfra.buildbuddy.ci.bes import Output, merge, read

#: `bb remote build` materializes an output the stream reports at `path` here.
BB_OUT_PREFIX = "bb-out/"


@dataclasses.dataclass(frozen=True)
class Release:
    """A release and its ordered (Bazel target, published filename) pairs."""

    pkg: str
    assets: tuple[tuple[str, str], ...]
    tests: str = ""
    bazel_flags: str = ""
    release_metadata: bool = False
    metadata_platform: str = ""

    @property
    def uses_default_config(self) -> bool:
        """Whether this row was built under the same Bazel config as bazel-ci."""
        return not self.bazel_flags

    def as_matrix_row(self) -> dict[str, str]:
        return {
            "pkg": self.pkg,
            "targets": " ".join(target for target, _ in self.assets),
            "tests": self.tests,
            "bazel_flags": self.bazel_flags,
            "release_metadata": str(self.release_metadata).lower(),
            "metadata_platform": self.metadata_platform,
        }


def load_releases(artifact_targets: Path, skills_registry: Path) -> list[Release]:
    """Every release row, from the two SSOT files release.yml has always read."""
    return parse_releases(artifact_targets.read_text(), skills_registry.read_text())


def parse_releases(artifact_targets_json: str, skills_registry_json: str) -> list[Release]:
    """Parse the release roster for one source revision."""
    doc = json.loads(artifact_targets_json)
    pins = doc["pins"]
    rows = [
        Release(
            pkg=name,
            assets=tuple((pin["target"], pin["filename"]) for pin in owned),
            tests=entry.get("tests", ""),
            bazel_flags=entry.get("bazelFlags", ""),
            release_metadata=entry.get("releaseMetadata", False),
            metadata_platform=entry.get("metadataPlatform", ""),
        )
        for name, entry in doc["releases"].items()
        if (owned := [pin for pin in pins.values() if pin["release"] == name])
    ]
    # One release per deployable skill; skills/skills_registry.json is the SSOT.
    # defs.bzl generates the frontmatter test beside the archive, from the same
    # macro name. Derive its label from the archive target rather than duplicating
    # a package path or adding another registry field.
    skills = json.loads(skills_registry_json)["skills"]
    rows.extend(
        Release(pkg=skill["pkg"], assets=((skill["target"], skill["filename"]),), tests=_skill_frontmatter_test(skill))
        for skill in skills
    )
    return rows


def _skill_frontmatter_test(skill: Mapping[str, object]) -> str:
    """Derive a skill's sibling frontmatter test label from its archive label."""
    pkg = skill.get("pkg", "<unknown>")
    target = skill.get("target")
    if not isinstance(target, str):
        raise ValueError(f"skill {pkg!r} archive target must be a Bazel label; got {target!r}")
    try:
        archive = BazelLabel.parse(target)
    except ValueError as error:
        raise ValueError(f"skill {pkg!r} has invalid archive target {target!r}: {error}") from error
    if not archive.name.endswith("_skill") or archive.name == "_skill":
        raise ValueError(
            f"skill {pkg!r} archive target {target!r} must name a `<name>_skill` target "
            "to derive its sibling `<name>_frontmatter_test`"
        )
    test = dataclasses.replace(archive, name=f"{archive.name.removesuffix('_skill')}_frontmatter_test")
    return str(test)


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


def resolve_asset(by_label: Mapping[str, list[Output]], target: str, filename: str) -> str:
    """Return the invocation-reported default output under `bb-out/`, checking its basename."""
    return BB_OUT_PREFIX + resolve_asset_output(by_label, target, filename).path


def release_paths(release: Release, by_label: Mapping[str, list[Output]]) -> list[str]:
    return [resolve_asset(by_label, target, filename) for target, filename in release.assets]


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


def nix_override_assets(artifact_targets: Path, by_label: Mapping[str, list[Output]]) -> list[tuple[str, Output]]:
    """(pin name, default output) for every pin whose release is in the nix PR gate."""
    return [
        (name, resolve_asset_output(by_label, target, filename))
        for name, (target, filename) in _NixWheelInputs.load(artifact_targets).assets.items()
    ]


def main(argv: list[str] | None = None) -> None:
    common = argparse.ArgumentParser(add_help=False)
    common.add_argument("--artifact-targets", type=Path, default=Path("devinfra/ci/artifact_targets.json"))
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    paths_cmd = commands.add_parser(
        "release-paths", parents=[common], help="print one bb-out/ path per asset of --release, in SSOT order"
    )
    paths_cmd.add_argument(
        "--invocations",
        required=True,
        help="comma-separated invocation ids of the build that produced the assets "
        "(a bb-remote step's bazel_invocation_ids output)",
    )
    paths_cmd.add_argument("--release", required=True, help="release pkg name (a release.yml matrix row's pkg)")
    paths_cmd.add_argument("--skills-registry", type=Path, default=Path("skills/skills_registry.json"))
    commands.add_parser("nix-wheel-inputs", parents=[common], help="print Bazel targets and Nix checks as step outputs")
    args = parser.parse_args(argv)
    if args.command == "nix-wheel-inputs":
        inputs = _NixWheelInputs.load(args.artifact_targets)
        print("bazel_targets=" + " ".join(target for target, _ in inputs.assets.values()))
        print("nix_checks=" + " ".join(f".#checks.x86_64-linux.artifact-{name}" for name in inputs.releases))
        return

    merged = merge(read(invocation_id) for invocation_id in args.invocations.split(",") if invocation_id)
    if merged is None:
        raise SystemExit("--invocations is empty; the build step must expose its bazel_invocation_ids")
    by_label = merged.by_label()

    releases = [r for r in load_releases(args.artifact_targets, args.skills_registry) if r.pkg == args.release]
    if not releases:
        raise SystemExit(f"no release named {args.release!r} in the SSOT")
    (release,) = releases
    try:
        paths = release_paths(release, by_label)
    except ValueError as error:
        raise SystemExit(str(error)) from error
    print("\n".join(paths))


if __name__ == "__main__":
    main()
