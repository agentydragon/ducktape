# /// script
# requires-python = ">=3.12"
# dependencies = ["PyGithub>=1.77", "pydantic>=2.0", "httpx>=0.27"]
# ///
"""Sync pins to published content identified by the last CI-eligible devel source.

Expects GH_TOKEN, BUILDBUDDY_API_KEY, and the pinned bbapi on PATH. Missing
evidence retains pins; release creation time never determines desired content.
"""

import argparse
import base64
import dataclasses
import io
import os
import sys
import zipfile
from collections import defaultdict
from pathlib import Path

# Add repo root to path for devinfra.ci imports when running via uv
_REPO_ROOT = Path(__file__).parent.parent.parent
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

import httpx
from github import Auth, Github
from github.GithubException import GithubException, UnknownObjectException
from github.Repository import Repository

from devinfra.ci.artifacts import REPO, Artifact, Pin, Sources, release_asset_url, sources_path, url_sha256
from devinfra.ci.pin_publication import (
    desired_tags,
    failed_pin_tests,
    job_attempts,
    publication_source,
    read_build,
    read_pin_test_evidence,
    source_configuration,
)
from devinfra.ci.publication_test_verdicts import TestEvidenceStatus

# gazelle:include_dep @pypi//httpx

_SOURCE_ERRORS = (GithubException, ValueError, KeyError, TypeError)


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


@dataclasses.dataclass(frozen=True)
class PinUpdate:
    sources: Sources
    packages: list[str]

    def contents(self) -> str:
        return self.sources.model_dump_json(indent=2) + "\n"


def plan_sync(repo: Repository, devel_sha: str, sources: Sources) -> PinUpdate | None:
    try:
        selected = publication_source(repo, devel_sha)
        config = source_configuration(repo, selected[0]) if selected else None
        checkout_config = source_configuration(repo, devel_sha) if selected and selected[0] != devel_sha else config
    except _SOURCE_ERRORS:
        print("CI source or configuration unavailable; retaining pins")
        return None
    if selected is None or config is None or config.rbe_image is None or checkout_config is None:
        print("CI-eligible devel source is pending, unavailable or outside the scan limit; retaining pins")
        return None
    source_commit, run = selected
    print(f"Selecting published content from CI-eligible devel source {source_commit}")
    artifacts_by_release: dict[str, dict[str, Artifact]] = defaultdict(dict)
    checkout_artifacts: dict[str, dict[str, Artifact]] = defaultdict(dict)
    for artifact in config.artifacts:
        artifacts_by_release[artifact.release_tag_prefix][artifact.pkg] = artifact
    for artifact in checkout_config.artifacts:
        checkout_artifacts[artifact.release_tag_prefix][artifact.pkg] = artifact
    checkout_releases = set(checkout_config.releases)
    releases = [
        release
        for release in config.releases
        if release in checkout_releases and artifacts_by_release[release.pkg] == checkout_artifacts[release.pkg]
    ]
    incompatible = sorted(release.pkg for release in set(config.releases).difference(releases))
    if incompatible:
        print(f"Release definitions changed since {source_commit}; retaining pins for {', '.join(incompatible)}")
    normal_attempt, successful_jobs = job_attempts(run.jobs(_filter="latest"), run_attempt=run.run_attempt)
    tags = desired_tags(
        releases,
        source_commit=source_commit,
        run_id=str(run.id),
        attempt=normal_attempt,
        rbe_image=config.rbe_image,
        successful_jobs=successful_jobs,
        read=read_build,
    )
    has_test_groups = any(release.tests and release.pkg in tags for release in releases)
    tests = None
    if normal_attempt and has_test_groups:
        tests = read_pin_test_evidence(
            source_commit=source_commit, run_id=str(run.id), attempt=normal_attempt, rbe_image=config.rbe_image
        )
        if tests.problem and not tests.summaries:
            print(f"Using build-based pin selection for {source_commit} ({tests.problem})")
    candidates: dict[str, Pin] = {}
    groups_evaluated = 0
    groups_held = 0
    for release in releases:
        if not (tag := tags.get(release.pkg)):
            print(f"{release.pkg}: no verified build identity; retaining pins")
            continue
        owned = artifacts_by_release.get(release.pkg)
        if not owned:
            continue
        if tests is not None:
            if release.tests and tests.status is TestEvidenceStatus.VERIFIED:
                groups_evaluated += 1
            if failures := failed_pin_tests(tests, release.tests):
                groups_held += 1
                print(
                    f"{release.pkg}: retaining pins because {', '.join(failures)} failed in bazel-ci on {source_commit}"
                )
                continue
        try:
            published = repo.get_release(tag)
            if published.tag_name != tag or published.draft or published.prerelease:
                raise ValueError("release is not the selected published content")
            assets = {asset["name"]: asset for asset in published.raw_data["assets"]}
            group: dict[str, Pin] = {}
            for artifact in owned.values():
                asset = assets.get(artifact.filename)
                stored_digest = asset.get("digest") if asset else None
                if not isinstance(stored_digest, str) or not stored_digest.startswith("sha256:"):
                    raise ValueError("release asset has no SHA-256 digest")
                expected = bytes.fromhex(stored_digest.removeprefix("sha256:"))
                if len(expected) != 32:
                    raise ValueError("release asset has an invalid SHA-256 digest")
                url = release_asset_url(tag, artifact.filename)
                current = sources.pins.get(artifact.pkg)
                value = current.sha256 if current and current.url == url else url_sha256(url)
                if base64.b64decode(value, validate=True) != expected:
                    raise ValueError("release asset SHA-256 does not match downloaded or pinned bytes")
                group[artifact.pkg] = Pin(url=url, sha256=value)
            candidates.update(group)
        except UnknownObjectException:
            print(
                f"{release.pkg}: GitHub could not find published release {tag}; retaining group pins. "
                f"If the release is absent, rerun push CI run {run.id} for {source_commit} to publish it."
            )
        except (GithubException, httpx.HTTPError, ValueError, KeyError, TypeError) as error:
            print(f"{release.pkg}: release unavailable or unverifiable ({type(error).__name__}); retaining group pins")

    if not has_test_groups:
        evidence_status = "not-needed"
    elif tests is None:
        evidence_status = TestEvidenceStatus.UNKNOWN.value
    else:
        evidence_status = tests.status.value
    print(f"Pin test gate: evidence={evidence_status}, groups_evaluated={groups_evaluated}, groups_held={groups_held}")

    # The shared wheel moved its modules from aiquota to dashboard.aiquota.
    # Until all three releases have crossed that boundary, keep both consumers
    # with the matching library, including the desktop release's extension.
    quota_pins = {"aiquota", "dashboard-desktop", "dashboard-extension", "claude-statusline"}
    if quota_pins.intersection(candidates) and not quota_pins <= candidates.keys():
        print("Retaining quota library and consumer pins until all three releases are verified")
        for name in quota_pins:
            candidates.pop(name, None)

    # The candidate for either package must work with the candidate or current
    # pin for the other package. Keep both pins if the pair cannot be verified.
    paired_packages = ("ducktape-util", "ducktape-git-hooks")
    if any(name in candidates and candidates[name] != sources.pins.get(name) for name in paired_packages):
        try:
            wheels = []
            for name in paired_packages:
                pin = candidates.get(name) or sources.pins.get(name)
                if pin is None:
                    raise ValueError(f"no {name} wheel available")
                wheels.append(download_wheel(pin.url))
            if missing := missing_wheel_imports(wheels[0], wheels[1]):
                raise ValueError(", ".join(missing))
        except (httpx.HTTPError, ValueError, zipfile.BadZipFile) as error:
            print(f"ducktape-util/ducktape-git-hooks: keeping existing pins; {error}")
            for owned in artifacts_by_release.values():
                if any(name in paired_packages for name in owned):
                    for artifact in owned.values():
                        candidates.pop(artifact.pkg, None)

    updated = [pkg for pkg, pin in candidates.items() if pin != sources.pins.get(pkg)]
    if not updated:
        print("No pin changes")
        return None
    sources.pins.update(candidates)
    return PinUpdate(sources, updated)


_SYNC_ATTEMPTS = 4
_PIN_PATH = "nix/artifact-pins.json"
_COMMIT_MUTATION = """
mutation CommitPins($input: CreateCommitOnBranchInput!) {
  createCommitOnBranch(input: $input) {
    commit { oid }
  }
}
"""


def _sync_and_push(repo: Repository) -> None:
    token = os.environ["APP_TOKEN"]
    with httpx.Client(headers={"Authorization": f"Bearer {token}"}, timeout=30.0) as client:
        for _ in range(_SYNC_ATTEMPTS):
            head = repo.get_branch("devel").commit.sha
            pin_file = repo.get_contents(_PIN_PATH, ref=head)
            if isinstance(pin_file, list):
                raise SystemExit(f"Expected a pin file at {_PIN_PATH} in {head}")
            update = plan_sync(repo, head, Sources.model_validate_json(pin_file.decoded_content))
            if update is None:
                if repo.get_branch("devel").commit.sha == head:
                    print(f"No pin changes from {head}")
                    return
                print(f"devel advanced during pin sync from {head}")
                continue

            # Apply only to the exact branch tip whose pin file we used.
            response = client.post(
                "https://api.github.com/graphql",
                json={
                    "query": _COMMIT_MUTATION,
                    "variables": {
                        "input": {
                            "branch": {"repositoryNameWithOwner": REPO, "branchName": "devel"},
                            "expectedHeadOid": head,
                            "message": {"headline": f"chore: sync artifact pins ({', '.join(update.packages)})"},
                            "fileChanges": {
                                "additions": [
                                    {
                                        "path": _PIN_PATH,
                                        "contents": base64.b64encode(update.contents().encode()).decode(),
                                    }
                                ]
                            },
                        }
                    },
                },
            )
            response.raise_for_status()
            payload = response.json()
            if errors := payload.get("errors"):
                if all(error.get("type") == "STALE_DATA" for error in errors):
                    print(f"devel advanced during pin write from {head}")
                    continue
                details = ", ".join(error.get("message", "Unknown GraphQL error") for error in errors)
                raise SystemExit(f"GitHub rejected pin update: {details.replace(token, '[REDACTED]')}")
            oid = payload["data"]["createCommitOnBranch"]["commit"]["oid"]
            print(f"Updated: {' '.join(update.packages)} in {oid}")
            return
    raise SystemExit(f"devel kept advancing during {_SYNC_ATTEMPTS} pin-sync attempts")


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--source-commit", help="checked-out devel SHA (dry runs may inspect historical devel CI)")
    mode.add_argument("--push", action="store_true", help="sync and push with the workflow's automation App")
    parser.add_argument(
        "--dry-run", action="store_true", help="verify candidates and print changes without writing pins"
    )
    args = parser.parse_args(argv)
    if args.push and args.dry_run:
        parser.error("--dry-run requires --source-commit")
    repo = Github(auth=Auth.Token(os.environ["GH_TOKEN"])).get_repo(REPO)
    if args.push:
        _sync_and_push(repo)
        return
    if args.source_commit != repo.get_branch("devel").commit.sha:
        if not args.dry_run:
            print("Devel advanced since checkout; retaining pins until the next sync")
            return
        print("Historical dry run; no pin changes will be written")
    pin_file = sources_path()
    update = plan_sync(repo, args.source_commit, Sources.model_validate_json(pin_file.read_text()))
    if update is None:
        return
    if args.dry_run:
        for pkg in update.packages:
            print(f"Would update {pkg}: {update.sources.pins[pkg].url}")
        return
    pin_file.write_text(update.contents())
    print(f"Updated: {' '.join(update.packages)}")
    if output := os.environ.get("GITHUB_OUTPUT"):
        with Path(output).open("a") as f:
            f.write(f"updated={', '.join(update.packages)}\n")


if __name__ == "__main__":
    main()
