"""Tests for the daily release prune."""

import subprocess
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest_bazel

from devinfra.ci.artifacts import Pin, Sources
from devinfra.ci.prune_releases import Release, historical_pin_sources, pinned_tags, releases_to_delete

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


def test_historical_pin_sources_include_superseded_pins(tmp_path: Path):
    def git(*args: str) -> None:
        subprocess.run(["git", "-C", tmp_path, *args], check=True, capture_output=True)

    git("init", "--quiet")
    pins_path = tmp_path / "artifact-pins.json"
    for tag in ["release%2Fexample%2Fsha256-aaaaaaaaaaaa", "release%2Fexample%2Fsha256-bbbbbbbbbbbb"]:
        url = f"https://github.com/agentydragon/ducktape/releases/download/{tag}/example.whl"
        pins_path.write_text(Sources(pins={"example": Pin(url=url, sha256="x")}).model_dump_json())
        git("add", pins_path.name)
        git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", tag)

    assert set().union(*map(pinned_tags, historical_pin_sources(pins_path))) == {
        "release/example/sha256-aaaaaaaaaaaa",
        "release/example/sha256-bbbbbbbbbbbb",
    }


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


if __name__ == "__main__":
    pytest_bazel.main()
