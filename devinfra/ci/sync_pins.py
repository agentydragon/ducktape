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
import re
import subprocess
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

from devinfra.ci.artifacts import REPO, Artifact, Pin, Sources, release_asset_url, sources_path, url_sha256
from devinfra.ci.pin_publication import desired_tags, job_attempts, publication_source, read_build, source_configuration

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

    def write(self, path: Path) -> None:
        path.write_text(self.sources.model_dump_json(indent=2) + "\n")
        print(f"Updated: {' '.join(self.packages)}")


def plan_sync(checkout_sha: str, *, dry_run: bool = False) -> PinUpdate | None:
    gh_token = os.environ["GH_TOKEN"]
    repo = Github(auth=Auth.Token(gh_token)).get_repo(REPO)
    devel_sha = repo.get_branch("devel").commit.sha
    if checkout_sha != devel_sha:
        if not dry_run:
            print("Devel advanced since checkout; retaining pins until the next sync")
            return None
        devel_sha = checkout_sha
        print("Historical dry run; no pin changes will be written")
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
    sources = Sources.model_validate_json(sources_path().read_text())
    candidates: dict[str, Pin] = {}
    for release in releases:
        if not (tag := tags.get(release.pkg)):
            print(f"{release.pkg}: no verified build identity; retaining pins")
            continue
        owned = artifacts_by_release.get(release.pkg)
        if not owned:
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
    if dry_run:
        for pkg in updated:
            print(f"Would update {pkg}: {candidates[pkg].url}")
        return None
    sources.pins.update(candidates)
    return PinUpdate(sources, updated)


_DEVEL_REF = "refs/heads/devel"
_SYNC_ATTEMPTS = 4


def _stale_push(output: str) -> bool:
    return re.search(
        r"^!\s+.*\[rejected\]\s+\((?:fetch first|non-fast-forward)\)", output, re.MULTILINE
    ) is not None or (
        re.search(r"^!\s+.*\[remote rejected\]\s+\(failed to update ref\)", output, re.MULTILINE) is not None
        and re.search(r"cannot lock ref 'refs/heads/devel': is at [0-9a-f]+ but expected [0-9a-f]+", output) is not None
    )


def _sync_and_push() -> None:
    pin_file = sources_path().absolute()
    checkout = pin_file.parent.parent

    def git(*args: str) -> str:
        return subprocess.check_output(["git", *args], cwd=checkout, text=True).strip()

    def remote_sha() -> str:
        return git("ls-remote", "--exit-code", "origin", _DEVEL_REF).split()[0]

    if git("status", "--porcelain", "--", str(pin_file)):
        raise SystemExit(f"Refusing to overwrite local changes in {pin_file}")

    app_slug = os.environ["APP_SLUG"]
    author = f"{app_slug}[bot]"
    email = f"{os.environ['APP_USER_ID']}+{author}@users.noreply.github.com"
    push_url = f"https://github.com/{os.environ['GITHUB_REPOSITORY']}.git"
    token = os.environ["APP_TOKEN"]
    encoded = base64.b64encode(f"x-access-token:{token}".encode()).decode()
    # The workflow disables checkout's persisted credentials. Supply the App
    # credential only for the push and keep it out of Git's arguments.
    push_env = os.environ | {
        "GIT_CONFIG_COUNT": "1",
        "GIT_CONFIG_KEY_0": f"http.{push_url}.extraheader",
        "GIT_CONFIG_VALUE_0": f"Authorization: Basic {encoded}",
        "LC_ALL": "C",
    }

    for _ in range(_SYNC_ATTEMPTS):
        git("fetch", "--no-tags", "origin", "devel")
        git("switch", "--detach", "FETCH_HEAD")
        checkout_sha = git("rev-parse", "HEAD")
        update = plan_sync(checkout_sha)
        current = remote_sha()
        if current != checkout_sha:
            print(f"devel advanced during pin sync from {checkout_sha} to {current}")
            continue
        if update is None:
            print(f"No pin changes from {checkout_sha}")
            return

        update.write(pin_file)
        message = f"chore: sync artifact pins ({', '.join(update.packages)})"
        git("-c", f"user.name={author}", "-c", f"user.email={email}", "commit", "-m", message, "--", str(pin_file))
        result = subprocess.run(
            ["git", "push", "--porcelain", push_url, f"HEAD:{_DEVEL_REF}"],
            cwd=checkout,
            env=push_env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            check=False,
        )
        output = result.stdout.replace(encoded, "[REDACTED]").replace(token, "[REDACTED]")
        if result.returncode == 0:
            print(output, end="")
            return

        print(output, end="", file=sys.stderr)
        if _stale_push(result.stdout) and (current := remote_sha()) != checkout_sha:
            print(f"devel advanced during pin push from {checkout_sha} to {current}")
            continue
        raise SystemExit("Pin push failed without a confirmed devel advance")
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
    if args.push:
        if args.dry_run:
            parser.error("--dry-run requires --source-commit")
        _sync_and_push()
    elif update := plan_sync(args.source_commit, dry_run=args.dry_run):
        update.write(sources_path())
        if output := os.environ.get("GITHUB_OUTPUT"):
            with Path(output).open("a") as f:
                f.write(f"updated={', '.join(update.packages)}\n")


if __name__ == "__main__":
    main()
