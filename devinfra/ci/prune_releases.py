# /// script
# requires-python = ">=3.12"
# dependencies = ["PyGithub>=1.77", "pydantic>=2.0", "httpx>=0.27", "more-itertools>=10.0"]
# ///
"""Report stale GitHub releases using the same source evidence as pin promotion.

Do not move this into the per-package release jobs. Each would page the whole release
list, and over GraphQL (`gh release list`) that many concurrent scans exhaust the
5,000/hour quota and fail the release lane. One pass a day over REST costs a few
hundredths of that.

Expects GH_TOKEN, BUILDBUDDY_API_KEY and the pinned bbapi on PATH.
"""

import argparse
import os
import sys
from collections import defaultdict
from datetime import UTC, datetime, timedelta
from pathlib import Path
from urllib.parse import unquote, urlsplit

# Add repo root to path for devinfra.ci imports when running via uv
_REPO_ROOT = Path(__file__).parent.parent.parent
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from github import Auth, Github
from pydantic import BaseModel, Field

from devinfra.ci.artifacts import RELEASE_DOWNLOAD_BASE, REPO, Sources, sources_path
from devinfra.ci.pin_publication import desired_tags, job_attempts, publication_source, read_build, source_configuration
from devinfra.ci.release_content_hash import tag_package

RETENTION_DAYS = 30
MAX_DELETES = 25


class Release(BaseModel, frozen=True):
    """The fields of a GitHub Release this decision needs."""

    tag: str
    created_at: datetime = Field(description="The source commit date used to rank releases")
    published_at: datetime | None = Field(description="When the release became public, if known")


def pinned_tags(sources: Sources) -> set[str]:
    """Managed tags that nix/artifact-pins.json currently fetches from.

    Deleting one of these 404s the nix build, so they are protected regardless of age.
    """
    prefix = f"{RELEASE_DOWNLOAD_BASE}/"
    tags = set()
    for pin in sources.pins.values():
        if pin.url.startswith(prefix):
            tag_path, _, _ = urlsplit(pin.url.removeprefix(prefix)).path.rpartition("/")
            tag = unquote(tag_path)
            if tag_package(tag) is not None:
                tags.add(tag)
    return tags


def releases_to_delete(releases: list[Release], *, pinned: set[str], cutoff: datetime) -> list[str]:
    """Managed tags older than the cutoff, minus the ones that must survive.

    Two protections, both load-bearing:

    - **Pinned tags**, because nix fetches them by URL.
    - **The release with the newest source commit date for each package**, so a
      late publication of an older commit cannot evict the newest source's release.
    """
    newest: dict[str, Release] = {}
    for release in releases:
        pkg = tag_package(release.tag)
        if pkg is None:
            continue
        if pkg not in newest or release.created_at > newest[pkg].created_at:
            newest[pkg] = release

    keep = pinned | {release.tag for release in newest.values()}
    return [
        release.tag
        for release in releases
        if tag_package(release.tag) is not None
        and release.published_at is not None
        and release.published_at < cutoff
        and release.tag not in keep
    ]


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source-commit", required=True, help="SHA of the devel checkout containing the current pins")
    parser.add_argument("--apply", action="store_true", help="delete releases and tags after computing the plan")
    args = parser.parse_args(argv)

    # per_page=100 is the API maximum; PyGithub defaults to 30, which is ~38 sequential
    # pages for this repo's ~1100 releases and took 16 minutes on the first real run.
    repo = Github(auth=Auth.Token(os.environ["GH_TOKEN"]), per_page=100).get_repo(REPO)
    if repo.get_branch("devel").commit.sha != args.source_commit:
        print("Devel advanced since checkout; skipping retention")
        return
    selected = publication_source(repo, args.source_commit)
    if selected is None:
        print("CI-eligible devel source is unavailable; skipping retention")
        return
    source_commit, run = selected
    config = source_configuration(repo, source_commit)
    if config.rbe_image is None:
        print("Selected devel source has no verified build configuration; skipping retention")
        return
    normal_attempt, successful_jobs = job_attempts(run.jobs(_filter="latest"), run_attempt=run.run_attempt)
    desired = desired_tags(
        config.releases,
        source_commit=source_commit,
        run_id=str(run.id),
        attempt=normal_attempt,
        rbe_image=config.rbe_image,
        successful_jobs=successful_jobs,
        read=read_build,
    )
    if not desired:
        print(f"No verified content identities for {source_commit}; skipping retention")
        return

    pinned = pinned_tags(Sources.model_validate_json(sources_path().read_text()))
    # Hold the API objects: the delete pass needs them, and re-listing to find them again
    # would pay for the whole pagination twice.
    published = {
        release.tag_name: release for release in repo.get_releases() if not release.draft and not release.prerelease
    }
    releases = [
        Release(tag=tag, created_at=release.created_at, published_at=release.published_at)
        for tag, release in published.items()
        if tag_package(tag) in desired
    ]
    stale = releases_to_delete(
        releases, pinned=pinned | set(desired.values()), cutoff=datetime.now(UTC) - timedelta(days=RETENTION_DAYS)
    )
    publication_dates = {release.tag: release.published_at for release in releases if release.published_at is not None}
    batch = sorted(stale, key=lambda tag: (publication_dates[tag], tag))[:MAX_DELETES]
    if repo.get_branch("devel").commit.sha != args.source_commit:
        print("Devel advanced during retention planning; discarding plan")
        return

    action = "deleting" if args.apply else "would delete"
    by_package: dict[str, int] = defaultdict(int)
    for tag in batch:
        by_package[tag_package(tag) or "?"] += 1
    print(
        f"CI source {source_commit}, {len(desired)} verified release groups, {len(published)} public releases, "
        f"{len(pinned)} pinned, {action} {len(batch)} of {len(stale)} eligible",
        flush=True,
    )
    packages = {release.pkg for release in config.releases}
    packages.update(pkg for tag in published if (pkg := tag_package(tag)) is not None)
    if unknown := sorted(packages - desired.keys()):
        print(f"Keeping all releases in {len(unknown)} groups without a verified identity ({', '.join(unknown)})")
    for pkg, count in sorted(by_package.items()):
        print(f"  {pkg}: {count}", flush=True)

    # Deleting a subset is safe and resumable: the keep/delete decision is computed over
    # the full listing before anything is removed, so a run that is cut short simply
    # leaves the remainder for tomorrow.
    for tag in batch:
        print(f"{action} {tag}", flush=True)
        if args.apply:
            published[tag].delete_release()
            repo.get_git_ref(f"tags/{tag}").delete()


if __name__ == "__main__":
    main()
