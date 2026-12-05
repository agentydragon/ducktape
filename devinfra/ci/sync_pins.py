# /// script
# requires-python = ">=3.12"
# dependencies = ["PyGithub>=1.77", "pydantic>=2.0", "httpx>=0.27"]
# ///
"""Sync nix/artifact-pins.json with the latest GitHub Release for each package.

For each pinned package, finds the latest release tag, compares the URL
against the current pin, and updates nix/artifact-pins.json if the pin is stale.

Expects: GH_TOKEN env var.
"""

import io
import os
import sys
import zipfile
from functools import cache
from pathlib import Path
from typing import Any

# Add repo root to path for devinfra.ci imports when running via uv
_REPO_ROOT = Path(__file__).parent.parent.parent
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

import httpx
from github import Auth, Github

from devinfra.ci.artifacts import ARTIFACTS, REPO, Pin, Sources, release_asset_url, sources_path, url_sha256
from devinfra.ci.release_content_hash import tag_package

# gazelle:include_dep @pypi//httpx


def missing_wheel_imports(util_wheel: bytes, git_hooks_wheel: bytes) -> list[str]:
    """Keep the git-hooks wheel paired with the utility module it imports."""
    with zipfile.ZipFile(io.BytesIO(util_wheel)) as wheel:
        available = set(wheel.namelist())

    if "util/otel.py" in available or "util/otel/__init__.py" in available:
        return []
    with zipfile.ZipFile(io.BytesIO(git_hooks_wheel)) as wheel:
        for path in wheel.namelist():
            if path.endswith(".py"):
                source = wheel.read(path)
                if b"util.otel" in source or b"from util import otel" in source:
                    return ["ducktape-git-hooks imports util.otel"]
    return []


def download_wheel(url: str) -> bytes:
    response = httpx.get(url, follow_redirects=True, timeout=30.0)
    response.raise_for_status()
    return response.content


def release_is_on_devel(repo: Any, tag: str, devel_sha: str, reachable: dict[str, bool]) -> bool:
    """Whether a release's Git tag points to a commit reachable from current devel.

    Release workflows can be manually dispatched from any ref.  A release from a
    feature branch must not become the repository-wide pin merely because it is
    newer than the last release from devel.
    """
    # GitHub ignores a release's target_commitish when the tag already exists.
    target = repo.get_git_ref(f"tags/{tag}").object
    while target.type == "tag":
        target = repo.get_git_tag(target.sha).object
    if target.type != "commit":
        return False
    if target.sha not in reachable:
        comparison = repo.compare(target.sha, devel_sha)
        reachable[target.sha] = comparison.status in {"ahead", "identical"}
    return reachable[target.sha]


def main() -> None:
    gh_token = os.environ["GH_TOKEN"]
    repo = Github(auth=Auth.Token(gh_token)).get_repo(REPO)

    # Prefer newer source commit dates, even if an older source was published later.
    # Scan the full list, not a newest-N window: with ~40 per-skill families
    # (skill-*), a rarely-changed skill's latest release can sit far down the
    # list, and truncating would silently freeze (or never create) its pin.
    releases = sorted(
        (r for r in repo.get_releases() if not r.draft and not r.prerelease), key=lambda r: r.created_at, reverse=True
    )
    devel_sha = repo.get_branch("devel").commit.sha
    reachable: dict[str, bool] = {}

    @cache
    def is_on_devel(tag: str) -> bool:
        # Grouped assets may share a tag. Let API errors abort the sync so an
        # unresolved newer release cannot cause pins to fall back to an older one.
        return release_is_on_devel(repo, tag, devel_sha, reachable)

    sources = Sources.model_validate_json(sources_path().read_text())

    releases_by_package = {
        artifact.pkg: next(
            (r for r in releases if tag_package(r.tag_name) == artifact.release_tag_prefix and is_on_devel(r.tag_name)),
            None,
        )
        for artifact in ARTIFACTS
    }
    artifacts_by_package = {artifact.pkg: artifact for artifact in ARTIFACTS}

    # The two pins are committed together. Check the proposed pair before
    # updating either one, regardless of release publication order.
    paired_packages = ("ducktape-util", "ducktape-git-hooks")
    selected_urls: dict[str, str] = {}
    for name in paired_packages:
        if release := releases_by_package[name]:
            selected_urls[name] = release_asset_url(release.tag_name, artifacts_by_package[name].filename)
        elif pin := sources.pins.get(name):
            selected_urls[name] = pin.url

    paired_changed = any(
        name in selected_urls and (name not in sources.pins or sources.pins[name].url != selected_urls[name])
        for name in paired_packages
    )
    blocked_pair = False
    if paired_changed:
        if len(selected_urls) != len(paired_packages):
            print("ducktape-util/ducktape-git-hooks: no compatible wheel pair available; keeping existing pins")
            blocked_pair = True
        else:
            missing = missing_wheel_imports(
                download_wheel(selected_urls["ducktape-util"]), download_wheel(selected_urls["ducktape-git-hooks"])
            )
            if missing:
                print(f"ducktape-util/ducktape-git-hooks: keeping existing pins; {', '.join(missing)}")
                blocked_pair = True

    updated = []
    for artifact in ARTIFACTS:
        if blocked_pair and artifact.pkg in paired_packages:
            continue
        release = releases_by_package[artifact.pkg]
        if not release:
            print(f"{artifact.pkg}: no release from devel found, skipping")
            continue
        tag = release.tag_name
        url = release_asset_url(tag, artifact.filename)
        pin = sources.pins.get(artifact.pkg)
        if pin and url == pin.url:
            print(f"{artifact.pkg}: up to date ({tag})")
            continue

        if pin is None and not any(asset.name == artifact.filename for asset in release.get_assets()):
            print(f"{artifact.pkg}: {tag} predates this asset, skipping")
            continue

        print(f"{artifact.pkg}: updating to {tag}")
        new_hash = url_sha256(url)
        if pin is None:
            sources.pins[artifact.pkg] = Pin(url=url, sha256=new_hash)
        else:
            pin.url = url
            pin.sha256 = new_hash
        print(f"{artifact.pkg}: {new_hash}")
        updated.append(artifact.pkg)

    if not updated:
        print("All pins up to date")
        return

    sources_path().write_text(sources.model_dump_json(indent=2) + "\n")
    print(f"Updated: {' '.join(updated)}")

    # Write updated package names for use in commit message
    updated_file = Path(os.environ.get("GITHUB_OUTPUT", "/dev/null"))
    with updated_file.open("a") as f:
        f.write(f"updated={', '.join(updated)}\n")


if __name__ == "__main__":
    main()
