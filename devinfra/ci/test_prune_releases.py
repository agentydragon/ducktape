"""Tests for the daily release prune."""

from datetime import UTC, datetime, timedelta
from pathlib import Path
from types import SimpleNamespace

import pytest
import pytest_bazel

from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.ci import prune_releases
from devinfra.ci.artifacts import Pin, Sources
from devinfra.ci.pin_publication import Configuration
from devinfra.ci.pin_publication_test_support import RBE, SOURCE, normal, output, release, run
from devinfra.ci.prune_releases import Release, pinned_tags, releases_to_delete

NOW = datetime(2026, 8, 6, tzinfo=UTC)
CUTOFF = NOW - timedelta(days=30)


def _release(tag: str, days_old: int) -> Release:
    date = NOW - timedelta(days=days_old)
    return Release(tag=tag, created_at=date, published_at=date)


def test_pinned_tags_reads_our_download_urls_and_ignores_foreign_ones():
    sources = Sources(
        pins={
            "example": Pin(
                url="https://github.com/agentydragon/ducktape/releases/download/"
                "release%2Fexample%2Fsha256-b4d67e3a82d8/example.whl",
                sha256="x",
            ),
            "skill-example": Pin(
                url="https://github.com/agentydragon/ducktape/releases/download/"
                "release/skill-example/sha256-cccccccccccc/example.skill",
                sha256="x",
            ),
            "foreign": Pin(url="https://github.com/example/foreign/releases/download/5.0.1/foreign", sha256="y"),
        }
    )
    assert pinned_tags(sources) == {"release/example/sha256-b4d67e3a82d8", "release/skill-example/sha256-cccccccccccc"}


def test_deletes_only_stale_releases():
    releases = [
        _release("release/example/sha256-aaaaaaaaaaaa", 60),
        _release("release/example/sha256-bbbbbbbbbbbb", 40),
        _release("release/example/sha256-cccccccccccc", 1),
    ]
    assert releases_to_delete(releases, pinned=set(), cutoff=CUTOFF) == [
        "release/example/sha256-aaaaaaaaaaaa",
        "release/example/sha256-bbbbbbbbbbbb",
    ]


def test_uses_publication_date_for_age_and_commit_date_for_newest():
    recent_backfill = "release/example/sha256-aaaaaaaaaaaa"
    old_backfill = "release/example/sha256-bbbbbbbbbbbb"
    newest_source = "release/example/sha256-cccccccccccc"
    unknown_publication = "release/example/sha256-dddddddddddd"
    releases = [
        Release(tag=recent_backfill, created_at=NOW - timedelta(days=120), published_at=NOW - timedelta(days=1)),
        Release(tag=old_backfill, created_at=NOW - timedelta(days=90), published_at=NOW - timedelta(days=35)),
        _release(newest_source, 60),
        Release(tag=unknown_publication, created_at=NOW - timedelta(days=85), published_at=None),
    ]
    assert releases_to_delete(releases, pinned=set(), cutoff=CUTOFF) == [old_backfill]


def test_keeps_the_newest_release_of_each_package_however_old():
    """A package whose content never changes publishes nothing new, so its live release ages out."""
    releases = [
        _release("release/skill-example/sha256-aaaaaaaaaaaa", 400),
        _release("release/example/sha256-bbbbbbbbbbbb", 90),
        _release("release/example/sha256-cccccccccccc", 80),
    ]
    assert releases_to_delete(releases, pinned=set(), cutoff=CUTOFF) == ["release/example/sha256-bbbbbbbbbbbb"]


def test_keeps_pinned_tags_however_old():
    sources = Sources(
        pins={
            "example": Pin(
                url="https://github.com/agentydragon/ducktape/releases/download/"
                "release%2Fexample%2Fsha256-aaaaaaaaaaaa/example.whl",
                sha256="x",
            )
        }
    )
    releases = [
        _release("release/example/sha256-aaaaaaaaaaaa", 400),
        _release("release/example/sha256-bbbbbbbbbbbb", 300),
        _release("release/example/sha256-cccccccccccc", 1),
    ]
    assert releases_to_delete(releases, pinned=pinned_tags(sources), cutoff=CUTOFF) == [
        "release/example/sha256-bbbbbbbbbbbb"
    ]


def test_ignores_history_outside_the_release_namespace():
    releases = [
        _release("v1.2.3", 400),
        _release("some-branch-tag", 400),
        _release("example-aaaaaaa", 400),
        _release("example-bbbbbbbbbbbb", 300),
        _release("release/example/sha256-cccccccccccc", 60),
        _release("release/example/sha256-dddddddddddd", 1),
    ]
    assert releases_to_delete(releases, pinned=set(), cutoff=CUTOFF) == ["release/example/sha256-cccccccccccc"]


def test_packages_are_independent():
    releases = [
        _release("release/example/sha256-aaaaaaaaaaaa", 90),
        _release("release/example/sha256-bbbbbbbbbbbb", 80),
        _release("release/skill-example-check/sha256-cccccccccccc", 90),
        _release("release/skill-example-check/sha256-dddddddddddd", 80),
    ]
    assert releases_to_delete(releases, pinned=set(), cutoff=CUTOFF) == [
        "release/example/sha256-aaaaaaaaaaaa",
        "release/skill-example-check/sha256-cccccccccccc",
    ]


class PruneRepo:
    def __init__(self) -> None:
        self.head = SOURCE
        self.advance_during_listing = False
        self.runs = [run()]
        self.runs[0].jobs = lambda **_: [
            SimpleNamespace(name="bazel-ci / Test & Build", status="completed", conclusion="success", run_attempt=1)
        ]
        self.inventory: list[SimpleNamespace] = []
        self.list_calls = 0
        self.deleted: list[tuple[str, str]] = []

    def get_branch(self, name: str) -> SimpleNamespace:
        assert name == "devel"
        return SimpleNamespace(commit=SimpleNamespace(sha=self.head))

    def get_workflow(self, path: str) -> SimpleNamespace:
        assert path == "ci.yml"
        return SimpleNamespace(get_runs=lambda **_: self.runs)

    def get_releases(self) -> list[SimpleNamespace]:
        self.list_calls += 1
        if self.advance_during_listing:
            self.head = "an unrelated new devel commit"
        return self.inventory

    def get_git_ref(self, ref: str) -> SimpleNamespace:
        return SimpleNamespace(delete=lambda: self.deleted.append(("tag", ref.removeprefix("tags/"))))

    def add_release(
        self, tag: str, days_old: int, *, published_days_old: int | None = None, draft: bool = False
    ) -> None:
        now = datetime.now(UTC)
        self.inventory.append(
            SimpleNamespace(
                tag_name=tag,
                draft=draft,
                prerelease=False,
                created_at=now - timedelta(days=days_old),
                published_at=now - timedelta(days=published_days_old if published_days_old is not None else days_old),
                delete_release=lambda: self.deleted.append(("release", tag)),
            )
        )


@pytest.fixture
def repo(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> PruneRepo:
    fake = PruneRepo()
    config = Configuration(
        releases=[
            release(pkg="example"),
            release(pkg="partial", targets="//pkg:left //pkg:right", filenames="left.whl right.whl"),
        ],
        artifacts=[],
        rbe_image=RBE,
    )
    build_id = str(invocation_id(run_id="200", attempt="1", role="build"))
    builds = {build_id: normal([output(), output("//pkg:left", "left.whl")])}
    pins = tmp_path / "pins.json"
    pins.write_text(
        Sources(
            pins={
                "example": Pin(
                    url="https://github.com/agentydragon/ducktape/releases/download/"
                    "release%2Fexample%2Fsha256-bbbbbbbbbbbb/wheel.whl",
                    sha256="hash",
                )
            }
        ).model_dump_json()
    )
    monkeypatch.setenv("GH_TOKEN", "test-token")
    monkeypatch.setattr(prune_releases, "Github", lambda **_: SimpleNamespace(get_repo=lambda _: fake))
    monkeypatch.setattr(prune_releases, "source_configuration", lambda _repo, _source: config)
    monkeypatch.setattr(prune_releases, "read_build", builds.get)
    monkeypatch.setattr(prune_releases, "sources_path", lambda: pins)
    return fake


def test_report_protects_reverted_content_current_pin_and_unknown_groups(
    repo: PruneRepo, capsys: pytest.CaptureFixture[str]
) -> None:
    reverted_a = "release/example/sha256-aaaaaaaaaaaa"
    pinned_b = "release/example/sha256-bbbbbbbbbbbb"
    old = "release/example/sha256-cccccccccccc"
    for tag, days_old in [
        (reverted_a, 90),
        (pinned_b, 80),
        (old, 70),
        ("release/example/sha256-dddddddddddd", 50),  # newest source, still older than the cutoff
        ("release/partial/sha256-eeeeeeeeeeee", 70),
        ("release/partial/sha256-ffffffffffff", 60),
        ("release/retired/sha256-eeeeeeeeeeee", 90),
        ("release/retired/sha256-ffffffffffff", 80),
        ("manual-v1", 700),
    ]:
        repo.add_release(tag, days_old)
    repo.add_release("release/example/sha256-111111111111", 60, draft=True)

    prune_releases.main(["--source-commit", SOURCE])

    assert [line for line in capsys.readouterr().out.splitlines() if line.startswith("would delete release/")] == [
        f"would delete {old}"
    ]
    assert repo.list_calls == 1
    assert repo.deleted == []


def test_devel_advance_during_listing_aborts_apply(repo: PruneRepo) -> None:
    repo.add_release("release/example/sha256-cccccccccccc", 90)
    repo.add_release("release/example/sha256-dddddddddddd", 80)
    repo.advance_during_listing = True

    prune_releases.main(["--source-commit", SOURCE, "--apply"])

    assert repo.list_calls == 1
    assert repo.deleted == []


@pytest.mark.parametrize("unavailable", ["pending-run", "configuration", "build"])
def test_no_source_evidence_skips_inventory(repo: PruneRepo, monkeypatch: pytest.MonkeyPatch, unavailable: str) -> None:
    if unavailable == "pending-run":
        repo.runs.append(run(attempt=2, status="in_progress"))
    elif unavailable == "configuration":
        monkeypatch.setattr(prune_releases, "source_configuration", lambda *_: Configuration([], [], None))
    else:
        monkeypatch.setattr(prune_releases, "read_build", lambda _: None)

    prune_releases.main(["--source-commit", SOURCE, "--apply"])

    assert repo.list_calls == 0
    assert repo.deleted == []


def test_apply_prioritizes_oldest_publication_in_one_bounded_batch(repo: PruneRepo) -> None:
    repo.add_release("release/example/sha256-ffffffffffff", 1)
    # GitHub lists newest publications first. Source dates have the opposite order.
    for index in range(39, 0, -1):
        repo.add_release(f"release/example/sha256-{index:012x}", 90 + index, published_days_old=80 - index)

    prune_releases.main(["--source-commit", SOURCE, "--apply"])

    assert repo.list_calls == 1
    assert len(repo.deleted) == 2 * prune_releases.MAX_DELETES
    assert [tag for kind, tag in repo.deleted if kind == "release"] == [
        f"release/example/sha256-{index:012x}" for index in range(1, prune_releases.MAX_DELETES + 1)
    ]


if __name__ == "__main__":
    pytest_bazel.main()
