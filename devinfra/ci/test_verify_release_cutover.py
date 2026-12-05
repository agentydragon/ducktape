from dataclasses import replace
from types import SimpleNamespace
from unittest.mock import Mock

import pytest
import pytest_bazel
from github import GithubException
from github.Repository import Repository

from devinfra.ci import verify_release_cutover
from devinfra.ci.artifacts import Pin, Sources, parse_artifacts
from devinfra.ci.release_assets import parse_releases
from devinfra.ci.verify_release_cutover import CutoverError, PublishedAsset, PublishedRelease, read_published_releases

REPO = "example-owner/example-ci"
BASE = f"https://github.com/{REPO}/releases/download"
BUNDLE_TAG = "release/bundle/sha256-1234567890ab"
SKILL_TAG = "release/skill-example/sha256-abcdef123456"
DIGEST = "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
PIN_HASH = "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="

TARGETS = """{
    "releases": {"bundle": {"releaseMetadata": true}},
    "pins": {
        "bundle": {"release": "bundle", "filename": "bundle-cli", "target": "//fake:cli"},
        "bundle-launcher": {"release": "bundle", "filename": "launcher", "target": "//fake:launcher"}
    }
}"""
SKILLS = """{
    "skills": [
        {"pkg": "skill-example", "filename": "example.skill", "target": "//fake:skill", "nix": false}
    ]
}"""


@pytest.fixture
def sources() -> Sources:
    return Sources(
        pins={
            "bundle": Pin(url=f"{BASE}/release%2Fbundle%2Fsha256-1234567890ab/bundle-cli", sha256=PIN_HASH),
            "bundle-launcher": Pin(url=f"{BASE}/{BUNDLE_TAG}/launcher", sha256=PIN_HASH),
            "third-party": Pin(url="https://upstream.example/third-party", sha256=PIN_HASH),
        }
    )


@pytest.fixture
def bundle() -> PublishedRelease:
    return PublishedRelease(
        tag=BUNDLE_TAG,
        on_devel=True,
        assets={
            name: PublishedAsset(url=f"{BASE}/{BUNDLE_TAG}/{name}", digest=DIGEST)
            for name in ("bundle-cli", "bundle-cli.release.json", "launcher", "launcher.release.json")
        },
    )


@pytest.fixture
def skill() -> PublishedRelease:
    return PublishedRelease(
        tag=SKILL_TAG,
        on_devel=True,
        assets={"example.skill": PublishedAsset(url=f"{BASE}/{SKILL_TAG}/example.skill", digest=None)},
    )


def check(sources: Sources, *published: PublishedRelease) -> None:
    verify_release_cutover.verify_cutover(
        parse_releases(TARGETS, SKILLS), parse_artifacts(TARGETS, SKILLS), sources, published, repo_name=REPO
    )


def test_cutover_accepts_shared_assets_and_an_unpinned_skill(
    sources: Sources, bundle: PublishedRelease, skill: PublishedRelease
) -> None:
    check(sources, bundle, skill)


@pytest.mark.parametrize("filename", ["launcher", "launcher.release.json"])
def test_release_must_have_every_required_asset(
    sources: Sources, bundle: PublishedRelease, skill: PublishedRelease, filename: str
) -> None:
    incomplete = replace(bundle, assets={name: asset for name, asset in bundle.assets.items() if name != filename})
    with pytest.raises(CutoverError, match="bundle: no published new-format release"):
        check(sources, incomplete, skill)


def test_a_non_nix_skill_still_needs_a_release(sources: Sources, bundle: PublishedRelease) -> None:
    with pytest.raises(CutoverError, match="skill-example: no published new-format release"):
        check(sources, bundle)


@pytest.mark.parametrize(
    "tag", ["bundle-1234567890ab", "release/bundle/sha256-1234567890AB", "release/bundle/sha256-abc"]
)
def test_only_new_format_tags_cover_roster(
    sources: Sources, bundle: PublishedRelease, skill: PublishedRelease, tag: str
) -> None:
    old = PublishedRelease(
        tag=tag,
        on_devel=True,
        assets={name: PublishedAsset(url=f"{BASE}/{tag}/{name}", digest=DIGEST) for name in bundle.assets},
    )
    with pytest.raises(CutoverError, match="bundle: no published new-format release"):
        check(sources, old, skill)


@pytest.mark.parametrize(
    "pin_path",
    ["bundle-1234567890ab/launcher", "release/other/sha256-1234567890ab/launcher", f"{BUNDLE_TAG}/bundle-cli"],
)
def test_pin_must_use_its_expected_new_format_tag_and_asset(
    sources: Sources, bundle: PublishedRelease, skill: PublishedRelease, pin_path: str
) -> None:
    sources.pins["bundle-launcher"].url = f"{BASE}/{pin_path}"
    with pytest.raises(CutoverError, match="bundle-launcher: pin must reference"):
        check(sources, bundle, skill)


def test_managed_pin_must_exist(sources: Sources, bundle: PublishedRelease, skill: PublishedRelease) -> None:
    del sources.pins["bundle-launcher"]
    with pytest.raises(CutoverError, match="bundle-launcher: missing pin"):
        check(sources, bundle, skill)


@pytest.mark.parametrize("digest", [None, "md5:deadbeef", DIGEST.replace("e3b0", "0000")])
def test_pin_hash_requires_matching_github_digest(
    sources: Sources, bundle: PublishedRelease, skill: PublishedRelease, digest: str | None
) -> None:
    assets = dict(bundle.assets)
    assets["launcher"] = replace(assets["launcher"], digest=digest)
    with pytest.raises(CutoverError, match=r"bundle-launcher: .*digest"):
        check(sources, replace(bundle, assets=assets), skill)


def test_pin_cannot_point_to_unreachable_release(
    sources: Sources, bundle: PublishedRelease, skill: PublishedRelease
) -> None:
    other_tag = "release/bundle/sha256-aaaaaaaaaaaa"
    other_bundle = PublishedRelease(
        tag=other_tag,
        on_devel=True,
        assets={name: PublishedAsset(url=f"{BASE}/{other_tag}/{name}", digest=DIGEST) for name in bundle.assets},
    )
    with pytest.raises(CutoverError, match=r"bundle-launcher: .*missing from a published release reachable from devel"):
        check(sources, replace(bundle, on_devel=False), other_bundle, skill)


def test_github_release_uses_tag_commit_and_uploaded_assets() -> None:
    repo = Mock(spec=Repository)
    release = Mock(tag_name=BUNDLE_TAG, draft=False, prerelease=False, target_commitish="moving-branch")
    release.get_assets.return_value = [
        SimpleNamespace(name="uploaded", state="uploaded", browser_download_url="https://assets.example", digest=None),
        SimpleNamespace(name="failed", state="starter"),
    ]
    repo.get_releases.return_value = [
        Mock(tag_name=BUNDLE_TAG, draft=True, prerelease=False),
        Mock(tag_name=BUNDLE_TAG, draft=False, prerelease=True),
        release,
    ]
    repo.get_git_ref.return_value.object = SimpleNamespace(type="tag", sha="tag-object")
    repo.get_git_tag.return_value.object = SimpleNamespace(type="commit", sha="tag-commit")
    repo.compare.return_value.status = "ahead"
    (published,) = read_published_releases(repo, "devel-commit", {"bundle"})
    assert published.on_devel
    assert set(published.assets) == {"uploaded"}
    repo.get_git_ref.assert_called_once_with(f"tags/{BUNDLE_TAG}")
    repo.get_git_tag.assert_called_once_with("tag-object")
    repo.compare.assert_called_once_with("tag-commit", "devel-commit")


def test_api_error_cannot_be_reported_as_a_pass(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GH_TOKEN", "fake-token")
    github = Mock()
    github.return_value.__enter__ = Mock(side_effect=GithubException(403, {"message": "fake-token"}))
    github.return_value.__exit__ = Mock()
    monkeypatch.setattr(verify_release_cutover, "Github", github)
    with pytest.raises(SystemExit, match=r"^GitHub API request failed \(status 403\)\.$"):
        verify_release_cutover.main()


if __name__ == "__main__":
    pytest_bazel.main()
