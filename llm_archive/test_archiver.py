from __future__ import annotations

import tarfile
from collections.abc import Iterator
from datetime import UTC, datetime
from pathlib import Path
from typing import TYPE_CHECKING

import boto3
import pytest
import pytest_bazel
from moto import mock_aws

from llm_archive.archiver import SourceChangedError, archive_name, run, run_prefix
from llm_archive.borg import BorgRepository, find_pinned_borg_binary
from llm_archive.object_store import ObjectStore, RateLimiter
from llm_archive.settings import PrefixSettings, Settings

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

BUCKET = "test-raw-events"
PREFIX = "events/otel/test-project/"
LABEL = "test-otel"
# Noon on the third day: the first two days are finished, the third is still being written.
NOW = datetime(2026, 3, 3, 12, tzinfo=UTC)
HISTORY = b'{"role": "user", "content": "the same long conversation prefix"}' * 200
OBJECTS = {
    f"{PREFIX}2026/03/01/10/15/first-day-a.json": HISTORY + b"turn 1",
    f"{PREFIX}2026/03/01/23/59/first-day-b.json": HISTORY + b"turn 2",
    f"{PREFIX}2026/03/02/08/00/second-day.json": HISTORY + b"turn 3",
    f"{PREFIX}2026/03/03/11/30/unfinished-day.json": HISTORY + b"turn 4",
}
FIRST_DAY_KEYS = {key for key in OBJECTS if "/2026/03/01/" in key}
# High enough that no read waits.
READ_BYTES_PER_SECOND = 1 << 40


@pytest.fixture
def s3(monkeypatch: pytest.MonkeyPatch) -> Iterator[S3Client]:
    monkeypatch.setenv("AWS_ACCESS_KEY_ID", "test-access-key")
    monkeypatch.setenv("AWS_SECRET_ACCESS_KEY", "test-secret-key")
    with mock_aws():
        client = boto3.client("s3", region_name="us-east-1")
        client.create_bucket(Bucket=BUCKET)
        for key, body in OBJECTS.items():
            client.put_object(Bucket=BUCKET, Key=key, Body=body)
        yield client


@pytest.fixture
def borg(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> BorgRepository:
    monkeypatch.setenv("BORG_BASE_DIR", str(tmp_path / "borg-home"))
    repository = BorgRepository(binary=find_pinned_borg_binary(), location=tmp_path / "repository")
    repository.create_if_missing()
    return repository


def settings(borg_location: Path, *, delete_source: bool) -> Settings:
    return Settings(
        s3_endpoint_url="http://s3.invalid",
        bucket=BUCKET,
        prefix=PREFIX,
        label=LABEL,
        repository=borg_location,
        live_window_days=1,
        delete_source=delete_source,
        max_read_bytes_per_second=READ_BYTES_PER_SECOND,
    )


def store(s3: S3Client) -> ObjectStore:
    return ObjectStore(
        client=s3, bucket=BUCKET, byte_limiter=RateLimiter(per_second=READ_BYTES_PER_SECOND), get_limiter=None
    )


def bucket_keys(s3: S3Client) -> set[str]:
    return {item["Key"] for item in s3.list_objects_v2(Bucket=BUCKET).get("Contents", [])}


def run_once(s3: S3Client, borg: BorgRepository, tmp_path: Path, *, delete_source: bool) -> None:
    run(store=store(s3), borg=borg, settings=settings(tmp_path / "repository", delete_source=delete_source), now=NOW)


def test_archives_each_finished_day_once_with_exact_bytes(s3: S3Client, borg: BorgRepository, tmp_path: Path) -> None:
    run_once(s3, borg, tmp_path, delete_source=False)
    run_once(s3, borg, tmp_path, delete_source=False)

    assert borg.archive_names() == {f"{LABEL}-2026-03-01", f"{LABEL}-2026-03-02"}
    for key, body in OBJECTS.items():
        if "/2026/03/03/" not in key:
            day = datetime.strptime(key.removeprefix(PREFIX)[:10], "%Y/%m/%d").date()
            assert borg.read(archive_name(LABEL, day), key) == body
    assert bucket_keys(s3) == OBJECTS.keys()


def test_deletes_archived_days_older_than_the_live_window(s3: S3Client, borg: BorgRepository, tmp_path: Path) -> None:
    run_once(s3, borg, tmp_path, delete_source=True)

    assert bucket_keys(s3) == OBJECTS.keys() - FIRST_DAY_KEYS
    for key in FIRST_DAY_KEYS:
        assert borg.read(f"{LABEL}-2026-03-01", key) == OBJECTS[key]


@pytest.mark.parametrize(
    "late_write",
    [
        pytest.param(f"{PREFIX}2026/03/01/23/59/late-arrival.json", id="new-object"),
        pytest.param(f"{PREFIX}2026/03/01/10/15/first-day-a.json", id="overwritten-object"),
    ],
)
def test_refuses_to_delete_a_day_that_changed_after_archiving(
    s3: S3Client, borg: BorgRepository, tmp_path: Path, late_write: str
) -> None:
    run_once(s3, borg, tmp_path, delete_source=False)
    s3.put_object(Bucket=BUCKET, Key=late_write, Body=b"written after the archive")

    with pytest.raises(SourceChangedError):
        run_once(s3, borg, tmp_path, delete_source=True)
    assert bucket_keys(s3) >= FIRST_DAY_KEYS


def test_rejects_folders_that_are_not_days(s3: S3Client, borg: BorgRepository, tmp_path: Path) -> None:
    s3.put_object(Bucket=BUCKET, Key=f"{PREFIX}2026/march/01/stray.json", Body=b"{}")

    with pytest.raises(ValueError, match="not a YYYY/MM/DD/ day folder"):
        run_once(s3, borg, tmp_path, delete_source=False)


RETIRED = "events/test-project/trace/"
RETIRED_OBJECTS = {
    f"{RETIRED}trace-a/event-1.json": HISTORY + b"trace a",
    f"{RETIRED}trace-b/event-2.json": HISTORY + b"trace b",
}
RETIRED_ARCHIVE = "test-trace-legacy"


def run_prefix_once(s3: S3Client, borg: BorgRepository, tmp_path: Path, *, delete_source: bool) -> None:
    run_prefix(
        store=store(s3),
        borg=borg,
        settings=PrefixSettings(
            s3_endpoint_url="http://s3.invalid",
            bucket=BUCKET,
            prefix=RETIRED,
            archive=RETIRED_ARCHIVE,
            repository=tmp_path / "repository",
            delete_source=delete_source,
            max_read_bytes_per_second=READ_BYTES_PER_SECOND,
        ),
        now=NOW,
    )


@pytest.fixture
def retired(s3: S3Client) -> S3Client:
    for key, body in RETIRED_OBJECTS.items():
        s3.put_object(Bucket=BUCKET, Key=key, Body=body)
    return s3


def test_archives_a_prefix_as_one_archive_then_deletes_only_it(
    retired: S3Client, borg: BorgRepository, tmp_path: Path
) -> None:
    run_prefix_once(retired, borg, tmp_path, delete_source=False)
    assert bucket_keys(retired) == OBJECTS.keys() | RETIRED_OBJECTS.keys()

    # The rerun finds the archive and goes straight to deleting.
    run_prefix_once(retired, borg, tmp_path, delete_source=True)

    assert borg.archive_names() == {RETIRED_ARCHIVE}
    for key, body in RETIRED_OBJECTS.items():
        assert borg.read(RETIRED_ARCHIVE, key) == body
    assert bucket_keys(retired) == OBJECTS.keys()


def test_refuses_to_delete_a_prefix_written_after_archiving(
    retired: S3Client, borg: BorgRepository, tmp_path: Path
) -> None:
    run_prefix_once(retired, borg, tmp_path, delete_source=False)
    retired.put_object(Bucket=BUCKET, Key=f"{RETIRED}trace-c/late.json", Body=b"written after the archive")

    with pytest.raises(SourceChangedError):
        run_prefix_once(retired, borg, tmp_path, delete_source=True)
    assert bucket_keys(retired) >= RETIRED_OBJECTS.keys()


def test_does_not_create_a_repository_without_its_parent(tmp_path: Path) -> None:
    # A volume that failed to mount must not get a fresh, ephemeral repository.
    repository = BorgRepository(binary=find_pinned_borg_binary(), location=tmp_path / "unmounted" / "repository")
    with pytest.raises(FileNotFoundError):
        repository.create_if_missing()
    assert not (tmp_path / "unmounted").exists()


def interrupt_import(borg: BorgRepository, name: str) -> None:
    with borg.import_tar(name) as stream:
        # A member header promising more data than follows, so Borg is mid-archive.
        member = tarfile.TarInfo("partial")
        member.size = 1 << 20
        stream.write(member.tobuf(format=tarfile.PAX_FORMAT) + b"x" * 4096)
        raise KeyboardInterrupt


def test_interrupted_import_releases_the_repository_lock(borg: BorgRepository, tmp_path: Path) -> None:
    with pytest.raises(KeyboardInterrupt):
        interrupt_import(borg, "interrupted")
    # Killed without cleanup, Borg leaves this directory for the next run to wait on.
    assert not (tmp_path / "repository" / "lock.exclusive").exists()
    assert "interrupted" not in borg.archive_names()


if __name__ == "__main__":
    pytest_bazel.main()
