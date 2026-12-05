from __future__ import annotations

import base64
import hashlib
from dataclasses import replace
from datetime import UTC, datetime, timedelta

import pytest
import pytest_bazel

from devinfra.buildbuddy.ci.bes import Invocation, Output
from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.ci import publication_test_verdicts
from devinfra.ci.artifacts import Artifact, Pin, Sources, release_asset_url
from devinfra.ci.plan_releases import is_published
from devinfra.ci.prune_releases import Release as ListedRelease, pinned_tags, releases_to_delete
from devinfra.ci.release_assets import Release
from devinfra.ci.release_content_hash import content_tag, release_content_hash_from_digests
from devinfra.ci.x.artifact_coordinator.coordinator import (
    AssetEvidence,
    BuildEvidence,
    LookupOutcome,
    PublishedRelease,
    RepositoryOperations,
    RetentionSchedule,
    reconcile,
)

NOW = datetime(2026, 10, 1, tzinfo=UTC)
WIDGET = Release("example-widget", (("//fake:widget", "widget.tar"),))
PAIR = Release("example-pair", (("//fake:left", "left.tar"), ("//fake:right", "right.tar")), tests="//fake:pair_test")
ARTIFACTS = [
    Artifact(pkg=WIDGET.pkg, filename="widget.tar"),
    Artifact(pkg="example-left", filename="left.tar", tag_pkg=PAIR.pkg),
    Artifact(pkg="example-right", filename="right.tar", tag_pkg=PAIR.pkg),
]


def output(target: str, filename: str, content: str) -> Output:
    return Output(target, f"bazel-bin/{filename}", "", hashlib.sha256(content.encode()).hexdigest(), "default")


def evidence(*outputs: Output, source: str = "test-source") -> BuildEvidence:
    identifier = str(invocation_id(run_id="100", attempt="1", role="build"))
    return BuildEvidence(
        source=source,
        branch="devel",
        event="push",
        run_id="100",
        attempt="1",
        build=Invocation(
            outputs=list(outputs),
            command="build",
            requested_patterns=("//...",),
            commit_sha=source,
            invocation_id=identifier,
            finished=True,
            successful=True,
        ),
        tests=publication_test_verdicts.TestEvidence(problem="unavailable test invocation"),
    )


A = output("//fake:widget", "widget.tar", "A")
B = output("//fake:widget", "widget.tar", "B")
TAG_A = content_tag(WIDGET.pkg, A.digest)
TAG_B = content_tag(WIDGET.pkg, B.digest)


def stamped_asset(content: str) -> AssetEvidence:
    digest = hashlib.sha256(content.encode()).digest()
    return AssetEvidence(f"sha256:{digest.hex()}", base64.b64encode(digest).decode())


class SimulatedRepository:
    def __init__(self) -> None:
        self.head = "test-head"
        self.sources = Sources(pins={"example-external": Pin(url="https://example.invalid/external", sha256="hash")})
        self.inventory: dict[str, ListedRelease] = {}
        self.published: dict[str, PublishedRelease] = {}
        self.events: list[tuple[str, str]] = []
        self.retention = RetentionSchedule()
        self.refuse_pin_push = False
        self.advance_at: str | None = None
        self.lookup_errors: set[str] = set()
        self.publish_results: dict[str, tuple[bool, PublishedRelease | None]] = {}
        self.publish_attempts: list[tuple[str, Release, str, publication_test_verdicts.TestGate]] = []

    def add_release(self, tag: str, days_ago: int, **assets: AssetEvidence) -> None:
        date = NOW - timedelta(days=days_ago)
        self.inventory[tag] = ListedRelease(tag=tag, created_at=date, published_at=date)
        self.published[tag] = PublishedRelease(assets=assets)

    def commit(self, expected_head: str, proposed: Sources) -> str | None:
        self.events.append(("push", expected_head))
        if self.advance_at == "push":
            self.head = "new-push-during-commit"
        if self.refuse_pin_push or self.head != expected_head:
            return None
        self.sources = proposed
        self.head += "+pins"
        return self.head

    def lookup(self, tag: str) -> PublishedRelease | LookupOutcome:
        if tag in self.lookup_errors:
            return LookupOutcome.UNAVAILABLE
        return self.published.get(tag, LookupOutcome.MISSING)

    def publish(self, source: str, release: Release, tag: str, gate: publication_test_verdicts.TestGate) -> bool:
        self.events.append(("publish", tag))
        self.publish_attempts.append((source, release, tag, gate))
        succeeded, uploaded = self.publish_results.get(tag, (False, None))
        if uploaded is not None:
            self.add_release(tag, 0, **uploaded.assets)
        return succeeded

    def list_releases(self) -> list[ListedRelease]:
        self.events.append(("list", self.head))
        if self.advance_at == "list":
            self.head = "new-pin-push-during-list"
            self.pin_widget(TAG_A)
        return list(self.inventory.values())

    def delete(self, tag: str) -> None:
        self.events.append(("delete", tag))
        del self.inventory[tag]
        del self.published[tag]

    def run(
        self, ci: BuildEvidence | None, *, eligible_source: str = "test-source", now: datetime = NOW, limit: int = 20
    ) -> None:
        reconcile(
            RepositoryOperations(
                devel_head=lambda: self.head,
                published_release=self.lookup,
                publish=self.publish,
                commit_pins=self.commit,
                list_releases=self.list_releases,
                delete_release=self.delete,
            ),
            head=self.head,
            eligible_source=eligible_source,
            evidence=ci,
            releases=[WIDGET, PAIR],
            artifacts=ARTIFACTS,
            current=self.sources,
            retention=self.retention,
            now=now,
            max_deletes=limit,
        )

    def pin_widget(self, tag: str) -> None:
        sha256 = self.published[tag].assets["widget.tar"].downloaded_sha256
        assert sha256 is not None
        self.sources.pins[WIDGET.pkg] = Pin(url=release_asset_url(tag, "widget.tar"), sha256=sha256)


@pytest.fixture
def repo() -> SimulatedRepository:
    result = SimulatedRepository()
    result.add_release(TAG_A, 90, **{"widget.tar": stamped_asset("A stamped bytes")})
    result.add_release(TAG_B, 40, **{"widget.tar": stamped_asset("B stamped bytes")})
    return result


def test_revert_can_lose_a_reused_release_under_old_ordering(repo: SimulatedRepository) -> None:
    repo.pin_widget(TAG_B)
    # The real planner skips publication of A when it finds A's tag.
    assert is_published(WIDGET, evidence(A).build.by_label(), repo.published.__contains__)
    legacy_delete = releases_to_delete(
        list(repo.inventory.values()), pinned=pinned_tags(repo.sources), cutoff=NOW - timedelta(days=30)
    )
    assert TAG_A in legacy_delete
    repo.delete(TAG_A)
    repo.run(evidence(A))
    assert pinned_tags(repo.sources) == {TAG_B}


def test_reconcile_promotes_a_to_b_and_back_before_pruning(repo: SimulatedRepository) -> None:
    repo.add_release(TAG_A, 55, **{"widget.tar": stamped_asset("A stamped bytes")})
    repo.run(evidence(A, source="original-a"), eligible_source="original-a", now=NOW - timedelta(days=54))
    assert pinned_tags(repo.sources) == {TAG_A}
    repo.head = "source-b"
    repo.run(evidence(B, source="source-b"), eligible_source="source-b", now=NOW - timedelta(days=39))
    assert pinned_tags(repo.sources) == {TAG_B}

    repo.head = "revert-a"
    repo.events.clear()
    repo.run(evidence(A))
    assert pinned_tags(repo.sources) == {TAG_A}
    assert TAG_A in repo.inventory
    assert [op for op, _ in repo.events] == ["push", "list"]
    repo.events.clear()
    repo.run(evidence(A))
    assert not repo.events  # No pin write or second daily inventory scan.


def test_pin_write_failure_keeps_desired_and_current_tags(repo: SimulatedRepository) -> None:
    stale = content_tag(WIDGET.pkg, "c" * 64)
    repo.add_release(stale, 60)
    repo.pin_widget(TAG_B)
    repo.refuse_pin_push = True
    repo.run(evidence(A))
    assert pinned_tags(repo.sources) == {TAG_B}
    assert set(repo.inventory) == {TAG_A, TAG_B}
    assert [op for op, _ in repo.events] == ["push", "list", "delete"]


def test_missing_revert_content_is_republished_then_pinned(repo: SimulatedRepository) -> None:
    repo.pin_widget(TAG_B)
    repo.delete(TAG_A)
    repo.events.clear()
    repo.publish_results[TAG_A] = (True, PublishedRelease(assets={"widget.tar": stamped_asset("recreated A")}))
    repo.run(evidence(A))
    assert pinned_tags(repo.sources) == {TAG_A}
    assert repo.publish_attempts == [("test-source", WIDGET, TAG_A, publication_test_verdicts.TestGate.KEEP)]
    assert [op for op, _ in repo.events] == ["publish", "push", "list", "delete"]
    assert repo.events[-1] == ("delete", TAG_B)


@pytest.mark.parametrize("failure", ["gate", "gate-existing", "lookup", "failed-publish", "partial-publish"])
def test_publication_failure_does_not_block_another_component(repo: SimulatedRepository, failure: str) -> None:
    left = output("//fake:left", "left.tar", "new left")
    right = output("//fake:right", "right.tar", "new right")
    tag = content_tag(
        PAIR.pkg, release_content_hash_from_digests([("left.tar", left.digest), ("right.tar", right.digest)])
    )
    ci = evidence(B, left, right)
    if failure in {"gate", "gate-existing"}:
        ci = replace(
            ci,
            tests=publication_test_verdicts.TestEvidence(
                problem="failed test sweep", failed_labels=frozenset({PAIR.tests})
            ),
        )
    if failure == "gate-existing":
        repo.add_release(tag, 70, **{"left.tar": stamped_asset("left"), "right.tar": stamped_asset("right")})
        repo.add_release(content_tag(PAIR.pkg, "f" * 64), 10)
    if failure == "lookup":
        repo.lookup_errors.add(tag)
    if failure == "failed-publish":
        repo.publish_results[tag] = (
            False,
            PublishedRelease(assets={"left.tar": stamped_asset("left"), "right.tar": stamped_asset("right")}),
        )
    if failure == "partial-publish":
        repo.publish_results[tag] = (True, PublishedRelease(assets={"left.tar": stamped_asset("left")}))
    repo.run(ci)
    assert pinned_tags(repo.sources) == {TAG_B}
    assert bool(repo.publish_attempts) == (failure in {"failed-publish", "partial-publish"})
    if failure == "gate-existing":
        assert tag in repo.inventory


@pytest.mark.parametrize("invalid", ["missing-release", "missing-asset", "failed-download", "wrong-digest"])
def test_unverified_group_leaves_all_its_pins_in_place(repo: SimulatedRepository, invalid: str) -> None:
    old_tag = content_tag(PAIR.pkg, "d" * 64)
    for artifact in ARTIFACTS[1:]:
        repo.sources.pins[artifact.pkg] = Pin(url=release_asset_url(old_tag, artifact.filename), sha256="old")
    left = output("//fake:left", "left.tar", "new left")
    right = output("//fake:right", "right.tar", "new right")
    new_tag = content_tag(
        PAIR.pkg, release_content_hash_from_digests([("left.tar", left.digest), ("right.tar", right.digest)])
    )
    right_asset = stamped_asset("new right stamped")
    assets = {"left.tar": stamped_asset("new left stamped")}
    if invalid == "failed-download":
        assets["right.tar"] = replace(right_asset, downloaded_sha256=None)
    if invalid == "wrong-digest":
        assets["right.tar"] = replace(right_asset, github_digest="sha256:" + "e" * 64)
    if invalid != "missing-release":
        repo.add_release(new_tag, 75, **assets)
        repo.add_release(content_tag(PAIR.pkg, "f" * 64), 10)
    repo.run(evidence(B, left, right))
    assert pinned_tags(repo.sources) == {TAG_B, old_tag}
    assert set(repo.sources.pins) == {WIDGET.pkg, "example-left", "example-right", "example-external"}
    if invalid != "missing-release":
        assert new_tag in repo.inventory
        assert repo.publish_attempts == []


def test_complete_group_promotes_together(repo: SimulatedRepository) -> None:
    left = output("//fake:left", "left.tar", "new left")
    right = output("//fake:right", "right.tar", "new right")
    tag = content_tag(
        PAIR.pkg, release_content_hash_from_digests([("left.tar", left.digest), ("right.tar", right.digest)])
    )
    left_asset, right_asset = stamped_asset("left stamped"), stamped_asset("right stamped")
    repo.add_release(tag, 0, **{"left.tar": left_asset, "right.tar": right_asset})
    repo.run(evidence(left, right))
    assert repo.sources.pins["example-left"] == Pin(
        url=release_asset_url(tag, "left.tar"), sha256=left_asset.downloaded_sha256 or ""
    )
    assert repo.sources.pins["example-right"] == Pin(
        url=release_asset_url(tag, "right.tar"), sha256=right_asset.downloaded_sha256 or ""
    )


@pytest.mark.parametrize("advance_at", ["push", "list"])
def test_head_advance_fences_mutations(repo: SimulatedRepository, advance_at: str) -> None:
    repo.pin_widget(TAG_B)
    repo.advance_at = advance_at
    # The scan snapshot predates an unrelated push that pins A.
    repo.run(evidence(A if advance_at == "push" else B))
    assert pinned_tags(repo.sources) == ({TAG_B} if advance_at == "push" else {TAG_A})
    assert set(repo.inventory) == {TAG_A, TAG_B}
    assert [op for op, _ in repo.events] == (["push"] if advance_at == "push" else ["list"])


@pytest.mark.parametrize(
    "ci",
    [
        None,
        evidence(A, source="old-source"),
        replace(evidence(A), branch="feature"),
        replace(evidence(A), event="workflow_dispatch"),
        replace(evidence(A), attempt="2"),
    ],
)
def test_unknown_or_ineligible_evidence_writes_nothing(repo: SimulatedRepository, ci: BuildEvidence | None) -> None:
    repo.pin_widget(TAG_B)
    repo.run(ci)
    assert pinned_tags(repo.sources) == {TAG_B}
    assert not repo.events


def test_exact_devel_evidence_can_reuse_a_matching_manual_publish(repo: SimulatedRepository) -> None:
    # GitHub release metadata contains a tag and stamped bytes. Its originating
    # commit is not the source of desired identity.
    repo.add_release(TAG_A, 0, **{"widget.tar": stamped_asset("A from manual feature publish")})
    repo.pin_widget(TAG_B)
    repo.run(evidence(A))
    assert pinned_tags(repo.sources) == {TAG_A}


def test_daily_retention_is_bounded_and_preserves_unknown_components(repo: SimulatedRepository) -> None:
    repo.pin_widget(TAG_B)
    stale = [content_tag(WIDGET.pkg, digit * 64) for digit in "123"]
    unknown = [content_tag(PAIR.pkg, digit * 64) for digit in "45"]
    for i, tag in enumerate([*stale, *unknown]):
        repo.add_release(tag, 80 - i)

    repo.run(evidence(B), limit=2)
    repo.run(evidence(B), limit=2)
    assert [op for op, _ in repo.events] == ["list", "delete", "delete"]
    assert set(unknown) <= repo.inventory.keys()
    assert TAG_B in repo.inventory

    repo.run(evidence(B), now=NOW + timedelta(days=1), limit=2)
    assert set(repo.inventory) == {TAG_B, *unknown}


if __name__ == "__main__":
    pytest_bazel.main()
