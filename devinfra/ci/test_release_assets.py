import json
from dataclasses import replace
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.bazel.workspace import BazelLabel
from devinfra.buildbuddy.ci.bes import Output
from devinfra.ci.release_assets import Release, parse_releases, release_paths, resolve_asset

BIN = "bazel-out/k8-fastbuild/bin"
SKILLS_REGISTRY = Path("skills/skills_registry.json")


def _skill_releases(target: object) -> list[Release]:
    return parse_releases(
        '{"pins": {}, "releases": {}}',
        json.dumps({"skills": [{"pkg": "skill-example", "target": target, "filename": "example.skill"}]}),
    )


def out(path: str, label: str = "//:a") -> Output:
    return Output(label=label, path=path, uri="u", digest="d", output_group="default")


def test_a_resolved_asset_is_the_streams_path_under_bb_out() -> None:
    """`bb remote build` materializes outputs on the runner under bb-out/."""
    asset = out(f"{BIN}/a.whl")
    by_label = {"//:a": [replace(asset, output_group="_validation"), replace(asset, aspect="mypy"), asset, asset]}
    assert resolve_asset(by_label, "//:a", "a.whl") == f"bb-out/{BIN}/a.whl"


def test_release_paths_follow_ssot_order() -> None:
    release = Release(pkg="p", assets=(("//:a", "a.whl"), ("//:b", "b.zip")))
    by_label = {"//:a": [out(f"{BIN}/a.whl")], "//:b": [out(f"{BIN}/b.zip", label="//:b")]}
    assert release_paths(release, by_label) == [f"bb-out/{BIN}/a.whl", f"bb-out/{BIN}/b.zip"]


@pytest.mark.parametrize(
    ("archive_target", "test_target"),
    [
        ("//:skill_skill", "//:skill_frontmatter_test"),
        ("//skills/examples:skill_skill", "//skills/examples:skill_frontmatter_test"),
        ("@repo//skills/examples:skill_skill", "@repo//skills/examples:skill_frontmatter_test"),
        ("@@canonical//skills/examples:skill_skill", "@@canonical//skills/examples:skill_frontmatter_test"),
    ],
)
def test_skill_release_derives_its_generated_sibling_frontmatter_test(archive_target: str, test_target: str) -> None:
    [release] = _skill_releases(archive_target)
    assert release == Release(pkg="skill-example", assets=((archive_target, "example.skill"),), tests=test_target)


@pytest.mark.parametrize(
    ("archive_target", "message"),
    [
        ("not a label", "invalid archive target"),
        ("//skills:other", "must name a `<name>_skill` target"),
        ("//skills/../invalid:skill_skill", "Invalid Bazel package"),
        (None, "archive target must be a Bazel label"),
    ],
)
def test_skill_release_rejects_malformed_archive_targets_with_skill_context(
    archive_target: object, message: str
) -> None:
    with pytest.raises(ValueError, match=message):
        _skill_releases(archive_target)


def test_every_registered_skill_has_a_valid_sibling_frontmatter_test() -> None:
    registry = json.loads(SKILLS_REGISTRY.read_text())
    skills = registry["skills"]
    releases = parse_releases('{"pins": {}, "releases": {}}', json.dumps(registry))
    assert len(releases) == len(skills)
    releases_by_pkg = {release.pkg: release for release in releases}
    assert len(releases_by_pkg) == len(skills)

    for skill in skills:
        release = releases_by_pkg[skill["pkg"]]
        archive = BazelLabel.parse(skill["target"])
        test = BazelLabel.parse(release.tests)
        assert release.assets == ((skill["target"], skill["filename"]),)
        assert (test.repo, test.package) == (archive.repo, archive.package)
        assert test.name == f"{archive.name.removesuffix('_skill')}_frontmatter_test"


@pytest.mark.parametrize(
    ("outputs", "error"),
    [
        ([], "not reported"),
        ([replace(out(f"{BIN}/lint.txt"), aspect="mypy")], "not reported"),
        ([out(f"{BIN}/a.whl"), out(f"{BIN}/extra.txt")], "default outputs"),
        ([out(f"{BIN}/renamed.whl")], "filename"),
    ],
    ids=["missing", "aspect-only", "ambiguous", "wrong-name"],
)
def test_asset_resolution_fails_loudly_before_publication(outputs: list[Output], error: str) -> None:
    with pytest.raises(ValueError, match=error):
        resolve_asset({"//:a": outputs}, "//:a", "a.whl")


if __name__ == "__main__":
    pytest_bazel.main()
