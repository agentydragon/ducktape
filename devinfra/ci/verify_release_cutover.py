"""Check readiness to remove legacy release tag readers."""

import base64
import os
import re
from collections.abc import Iterable, Iterator, Mapping
from dataclasses import dataclass
from functools import cache
from urllib.parse import unquote

from github import Auth, Github, GithubException
from github.Repository import Repository
from pydantic import ValidationError
from requests.exceptions import RequestException

from devinfra.ci.artifacts import Artifact, Sources, parse_artifacts
from devinfra.ci.release_assets import Release, parse_releases

REPO = "agentydragon/ducktape"
NEW_TAG = re.compile(r"release/([^/]+)/sha256-[0-9a-f]{12}")
SHA256_DIGEST = re.compile(r"sha256:([0-9a-f]{64})")


@dataclass(frozen=True)
class PublishedAsset:
    url: str
    digest: str | None


@dataclass(frozen=True)
class PublishedRelease:
    tag: str
    on_devel: bool
    assets: Mapping[str, PublishedAsset]


class CutoverError(ValueError):
    """The observed repository state does not satisfy the cutover conditions."""


def _download_path(url: str, base: str) -> tuple[str, str]:
    """GitHub emits raw tag slashes. Nix pins may percent-encode those slashes."""
    if not url.startswith(base) or "?" in url or "#" in url:
        return "", ""
    tag, _, filename = url.removeprefix(base).rpartition("/")
    return unquote(tag), unquote(filename)


def verify_cutover(
    releases: list[Release],
    artifacts: list[Artifact],
    sources: Sources,
    published: Iterable[PublishedRelease],
    *,
    repo_name: str,
) -> None:
    """Raise with every blocker in the supplied release and pin observations."""
    base = f"https://github.com/{repo_name}/releases/download/"
    required_assets = {}
    for release in releases:
        files = {name for _, name in release.assets}
        if release.release_metadata:
            files |= {f"{name}.release.json" for name in files}
        required_assets[release.pkg] = files
    if not required_assets or len(required_assets) != len(releases):
        raise CutoverError("release roster is empty or repeats a component")

    reachable_assets = {}
    covered = set()
    for published_release in published:
        match = NEW_TAG.fullmatch(published_release.tag)
        if not match or not published_release.on_devel:
            continue
        component = match[1]
        if component not in required_assets:
            continue
        assets = {
            name: asset
            for name, asset in published_release.assets.items()
            if _download_path(asset.url, base) == (published_release.tag, name)
        }
        reachable_assets[published_release.tag] = assets
        if required_assets[component] <= assets.keys():
            covered.add(component)

    errors = [
        f"{component}: no published new-format release reachable from devel with {', '.join(sorted(required_assets[component]))}"
        for component in sorted(required_assets.keys() - covered)
    ]
    managed_pins = {artifact.pkg for artifact in artifacts}
    errors.extend(
        f"{name}: unregistered Ducktape pin"
        for name in sorted(sources.pins.keys() - managed_pins)
        if sources.pins[name].url.startswith(base)
    )
    for artifact in artifacts:
        pin = sources.pins.get(artifact.pkg)
        if pin is None:
            errors.append(f"{artifact.pkg}: missing pin")
            continue
        tag, filename = _download_path(pin.url, base)
        match = NEW_TAG.fullmatch(tag)
        if not match or match[1] != artifact.release_tag_prefix or filename != artifact.filename:
            errors.append(
                f"{artifact.pkg}: pin must reference {artifact.filename} in a new-format {artifact.release_tag_prefix} release"
            )
            continue
        asset = reachable_assets.get(tag, {}).get(filename)
        if asset is None:
            errors.append(f"{artifact.pkg}: {filename} missing from a published release reachable from devel ({tag})")
            continue
        digest = SHA256_DIGEST.fullmatch(asset.digest or "")
        if digest is None:
            errors.append(f"{artifact.pkg}: GitHub has no valid SHA-256 digest for {filename} ({tag})")
        elif base64.b64encode(bytes.fromhex(digest[1])).decode("ascii") != pin.sha256:
            errors.append(f"{artifact.pkg}: pin SHA-256 differs from GitHub's digest for {filename} ({tag})")

    if errors:
        raise CutoverError("\n".join(errors))


def _tag_commit(repo: Repository, tag: str) -> str | None:
    # target_commitish may name a moving branch or be ignored when the tag already
    # exists. Use the tag's Git object as evidence of its actual source commit.
    target = repo.get_git_ref(f"tags/{tag}").object
    while target.type == "tag":
        target = repo.get_git_tag(target.sha).object
    return target.sha if target.type == "commit" else None


def read_published_releases(repo: Repository, devel_sha: str, components: set[str]) -> Iterator[PublishedRelease]:
    @cache
    def is_reachable(commit: str) -> bool:
        return repo.compare(commit, devel_sha).status in {"ahead", "identical"}

    for release in repo.get_releases():
        match = NEW_TAG.fullmatch(release.tag_name)
        if not match or match[1] not in components or release.draft or release.prerelease:
            continue
        commit = _tag_commit(repo, release.tag_name)
        on_devel = commit is not None and is_reachable(commit)
        assets = (
            {
                asset.name: PublishedAsset(asset.browser_download_url, asset.digest)
                for asset in release.get_assets()
                if asset.state == "uploaded"
            }
            if on_devel
            else {}
        )
        yield PublishedRelease(release.tag_name, on_devel, assets)


def _read_devel_file(repo: Repository, path: str, devel_sha: str) -> str:
    entry = repo.get_contents(path, ref=devel_sha)
    if isinstance(entry, list) or entry.type != "file":
        raise CutoverError(f"{path} is not a file on devel")
    return entry.decoded_content.decode("utf-8")


def verify_devel(repo: Repository) -> str:
    devel_sha = repo.get_branch("devel").commit.sha
    targets = _read_devel_file(repo, "devinfra/ci/artifact_targets.json", devel_sha)
    skills = _read_devel_file(repo, "skills/skills_registry.json", devel_sha)
    releases = parse_releases(targets, skills)
    artifacts = parse_artifacts(targets, skills)
    sources = Sources.model_validate_json(_read_devel_file(repo, "nix/artifact-pins.json", devel_sha))
    published = read_published_releases(repo, devel_sha, {release.pkg for release in releases})
    try:
        verify_cutover(releases, artifacts, sources, published, repo_name=repo.full_name)
    except CutoverError as error:
        raise CutoverError(f"Cutover blocked at devel {devel_sha}\n{error}") from error
    if repo.get_branch("devel").commit.sha != devel_sha:
        raise CutoverError("devel advanced during verification. Run the check again.")
    return devel_sha


def main() -> None:
    token = os.environ.get("GH_TOKEN")
    if not token:
        raise SystemExit("Set GH_TOKEN to a token with Contents read access.")
    try:
        with Github(auth=Auth.Token(token), per_page=100) as github:
            devel_sha = verify_devel(github.get_repo(REPO))
    # Do not print request details or configured pin URLs from validation errors.
    except GithubException as error:
        raise SystemExit(f"GitHub API request failed (status {error.status}).") from None
    except RequestException:
        raise SystemExit("GitHub API connection failed.") from None
    except ValidationError:
        raise SystemExit("Artifact registry or pin schema validation failed.") from None
    except CutoverError as error:
        raise SystemExit(str(error)) from None
    print(f"Release cutover checks passed at devel {devel_sha}.")


if __name__ == "__main__":
    main()
