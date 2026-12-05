"""Local experiment for coordinating artifact pin promotion and release retention."""

from __future__ import annotations

import base64
import re
from collections import defaultdict
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, date, datetime, timedelta
from enum import Enum, auto

from devinfra.buildbuddy.ci.bes import Invocation
from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.ci.artifacts import Artifact, Pin, Sources, release_asset_url
from devinfra.ci.prune_releases import RETENTION_DAYS, Release as ListedRelease, pinned_tags, releases_to_delete
from devinfra.ci.publication_test_verdicts import TestEvidence, TestGate
from devinfra.ci.release_assets import Release, resolve_asset_output
from devinfra.ci.release_content_hash import content_tag, release_content_hash_from_digests, tag_package


@dataclass(frozen=True)
class BuildEvidence:
    source: str
    branch: str
    event: str
    run_id: str
    attempt: str
    build: Invocation
    tests: TestEvidence

    def desired_tags(self, eligible_source: str, releases: Sequence[Release]) -> dict[str, str]:
        """Consume the normal build stream selected by trusted CI run discovery."""
        build = self.build
        if (
            self.event != "push"
            or self.branch != "devel"
            or self.source != eligible_source
            or build.commit_sha != eligible_source
            or build.invocation_id != str(invocation_id(run_id=self.run_id, attempt=self.attempt, role="build"))
            or not build.finished
            or build.command != "build"
            or build.requested_patterns != ("//...",)
        ):
            return {}
        outputs = build.by_label()
        desired = {}
        for release in releases:
            if not release.uses_default_config:
                continue
            try:
                digests = [
                    (filename, resolve_asset_output(outputs, target, filename).digest)
                    for target, filename in release.assets
                ]
                if all(re.fullmatch(r"[0-9a-f]{64}", digest) for _, digest in digests):
                    desired[release.pkg] = content_tag(release.pkg, release_content_hash_from_digests(digests))
            except ValueError:
                # Missing or ambiguous output leaves this package unknown.
                continue
        return desired


@dataclass(frozen=True)
class AssetEvidence:
    github_digest: str
    downloaded_sha256: str | None  # Nix base64 encoding, absent if the download failed or was skipped.

    def pin(self, url: str, current: Pin | None) -> Pin | None:
        sha256 = current.sha256 if current is not None and current.url == url else self.downloaded_sha256
        if sha256 is not None:
            try:
                digest = base64.b64decode(sha256, validate=True)
            except ValueError:
                return None
            if len(digest) == 32 and self.github_digest == f"sha256:{digest.hex()}":
                return Pin(url=url, sha256=sha256)
        return None


@dataclass(frozen=True)
class PublishedRelease:
    """Exact REST lookup of a public, non-prerelease tag and its asset evidence."""

    assets: Mapping[str, AssetEvidence]


class LookupOutcome(Enum):
    MISSING = auto()
    UNAVAILABLE = auto()


def proposed_pins(
    *,
    desired: Mapping[str, str],
    artifacts: Sequence[Artifact],
    published: Mapping[str, PublishedRelease],
    current: Sources,
) -> Sources:
    groups: dict[str, list[Artifact]] = defaultdict(list)
    for artifact in artifacts:
        groups[artifact.release_tag_prefix].append(artifact)

    updates: dict[str, Pin] = {}
    for package, tag in desired.items():
        release = published.get(tag)
        if release is None:
            continue
        group = {}
        for artifact in groups[package]:
            asset = release.assets.get(artifact.filename)
            url = release_asset_url(tag, artifact.filename)
            pin = asset.pin(url, current.pins.get(artifact.pkg)) if asset is not None else None
            if pin is None:
                break
            group[artifact.pkg] = pin
        else:
            updates.update(group)
    return Sources(pins=current.pins | updates)


def retention_candidates(
    *, desired: Mapping[str, str], current: Sources, releases: list[ListedRelease], now: datetime, max_deletes: int
) -> list[str]:
    """Protect desired content even if it is unpinned, and skip unknown packages."""
    candidates = releases_to_delete(
        releases, pinned=pinned_tags(current) | set(desired.values()), cutoff=now - timedelta(days=RETENTION_DAYS)
    )
    return sorted(tag for tag in candidates if tag_package(tag) in desired)[:max_deletes]


@dataclass
class RetentionSchedule:
    last_scan: date | None = None

    def claim(self, utc_day: date) -> bool:
        if self.last_scan is not None and self.last_scan >= utc_day:
            return False
        self.last_scan = utc_day
        return True


@dataclass(frozen=True)
class RepositoryOperations:
    """The experiment supplies these operations in memory."""

    devel_head: Callable[[], str]
    published_release: Callable[[str], PublishedRelease | LookupOutcome]
    publish: Callable[[str, Release, str, TestGate], bool]  # Source, release, desired tag, local test gate.
    commit_pins: Callable[[str, Sources], str | None]  # Compare-and-set, returns the resulting head.
    list_releases: Callable[[], list[ListedRelease]]
    delete_release: Callable[[str], None]


def reconcile(
    repo: RepositoryOperations,
    *,
    head: str,
    eligible_source: str,
    evidence: BuildEvidence | None,
    releases: Sequence[Release],
    artifacts: Sequence[Artifact],
    current: Sources,
    retention: RetentionSchedule,
    now: datetime,
    max_deletes: int,
) -> None:
    """Run under a single writer for pins and managed release deletion."""
    if max_deletes < 1:
        raise ValueError("max_deletes must be positive")
    if evidence is None or not (desired := evidence.desired_tags(eligible_source, releases)):
        return
    if repo.devel_head() != head:
        return

    published = {}
    for release in sorted(releases, key=lambda release: release.pkg):
        if (tag := desired.get(release.pkg)) is None:
            continue
        found = repo.published_release(tag)
        if found is LookupOutcome.MISSING:
            gate = evidence.tests.publication_gate(
                release.pkg, release.tests, action="released", uses_default_config=release.uses_default_config
            )
            if gate is TestGate.BLOCK:
                continue
            if repo.devel_head() != head:
                return
            if repo.publish(eligible_source, release, tag, gate):
                found = repo.published_release(tag)
        if isinstance(found, PublishedRelease):
            published[tag] = found
    proposed = proposed_pins(desired=desired, artifacts=artifacts, published=published, current=current)
    if proposed != current and (committed_head := repo.commit_pins(head, proposed)) is not None:
        current, head = proposed, committed_head

    if repo.devel_head() != head or not retention.claim(now.astimezone(UTC).date()):
        return
    candidates = retention_candidates(
        desired=desired, current=current, releases=repo.list_releases(), now=now, max_deletes=max_deletes
    )
    if repo.devel_head() == head:
        for tag in candidates:
            repo.delete_release(tag)
