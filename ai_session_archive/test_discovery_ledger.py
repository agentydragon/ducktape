# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep :testing
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from typing import BinaryIO
from unittest.mock import patch

import pytest_bazel
from sqlalchemy import select
from sqlalchemy.engine import Engine
from sqlalchemy.orm import sessionmaker

from ai_session_archive.database import FileVersionRow, ResticSnapshotRow, SnapshotFileRow
from ai_session_archive.ingest import ArchiveSource, SnapshotIngestor
from ai_session_archive.models import Harness
from ai_session_archive.restic import ResticChange, ResticFile, ResticRepository, ResticSnapshot
from ai_session_archive.source_paths import HarnessRoot

pytest_plugins = ["testing.postgres_fixtures", "ai_session_archive.testing"]

MACHINE_ID = "discovery-ledger-test"
PATH = "/.claude/projects/project/session.jsonl"
START = datetime(2026, 10, 1, tzinfo=UTC)


def _snapshot(number: int, parent_id: str | None = None) -> ResticSnapshot:
    return ResticSnapshot(
        id=f"snapshot-{number}",
        captured_at=START + timedelta(minutes=number),
        parent_id=parent_id,
        tree_id=f"tree-{number}",
        paths=("/.claude",),
    )


class MemoryResticRepository(ResticRepository):
    def __init__(self, snapshots: list[ResticSnapshot]) -> None:
        super().__init__(binary="unused", environment={})
        self.snapshots = snapshots
        self.listed_files: list[str] = []
        self.diffed: list[tuple[str, str]] = []
        self.dumped: list[str] = []
        self.on_dump: Callable[[str], None] | None = None
        self.contents: dict[str, bytes] = {}
        self.diff_changes: dict[tuple[str, str], list[ResticChange]] = {}
        self.listed_files_by_snapshot: dict[str, list[ResticFile]] = {}

    def list_snapshots(self) -> list[ResticSnapshot]:
        return list(self.snapshots)

    def list_files(self, snapshot_id: str, path: str | None = None) -> list[ResticFile]:
        self.listed_files.append(snapshot_id)
        return self.listed_files_by_snapshot.get(
            snapshot_id, [ResticFile(path=PATH, file_type="file", byte_size=1, modified_at=None)]
        )

    def diff_snapshots(self, before_id: str, after_id: str) -> list[ResticChange]:
        self.diffed.append((before_id, after_id))
        return self.diff_changes.get((before_id, after_id), [ResticChange(path=PATH, modifier="M")])

    def dump_to(self, snapshot_id: str, path: str, destination: BinaryIO) -> None:
        self.dumped.append(snapshot_id)
        if self.on_dump is not None:
            self.on_dump(snapshot_id)
        destination.write(self.contents.get(snapshot_id, b'{"type":"user","message":{"content":"same"}}\n'))


def _ingestor(engine: Engine, repository: MemoryResticRepository) -> SnapshotIngestor:
    return SnapshotIngestor(
        sessionmaker(engine, expire_on_commit=False),
        ArchiveSource(
            machine_id=MACHINE_ID,
            display_name="Discovery ledger test host",
            restic=repository,
            roots=(HarnessRoot(Harness.CLAUDE, "/.claude"),),
        ),
    )


def test_discovery_is_committed_before_oldest_file_starts(postgres_engine: Engine) -> None:
    snapshots = [_snapshot(3), _snapshot(1), _snapshot(2)]
    repository = MemoryResticRepository(snapshots)
    factory = sessionmaker(postgres_engine)
    observed: list[tuple[list[tuple[str, str, str]], int]] = []

    def inspect_first_dump(snapshot_id: str) -> None:
        if snapshot_id != "snapshot-1":
            return
        with factory() as db:
            rows = list(db.scalars(select(ResticSnapshotRow).where(ResticSnapshotRow.machine_id == MACHINE_ID)))
            file_rows = list(db.scalars(select(SnapshotFileRow)))
        observed.append(
            (sorted((row.snapshot_id, row.inventory_status, row.processing_status) for row in rows), len(file_rows))
        )

    repository.on_dump = inspect_first_dump
    report = _ingestor(postgres_engine, repository).ingest()
    assert observed == [
        (
            [
                ("snapshot-1", "complete", "pending"),
                ("snapshot-2", "pending", "pending"),
                ("snapshot-3", "pending", "pending"),
            ],
            1,
        )
    ]
    assert repository.dumped == ["snapshot-1", "snapshot-2", "snapshot-3"]
    assert report.snapshots_seen == report.snapshots_complete == 3
    assert report.snapshots_incomplete == 0


def test_new_snapshots_are_discovered_on_next_run_without_resetting_existing_rows(postgres_engine: Engine) -> None:
    first = _snapshot(1)
    second = _snapshot(2, parent_id=first.id)
    repository = MemoryResticRepository([first])
    ingestor = _ingestor(postgres_engine, repository)
    assert ingestor.ingest().snapshots_complete == 1
    repository.snapshots.append(second)
    assert ingestor.ingest().snapshots_complete == 2
    assert repository.dumped == [first.id, second.id]
    assert repository.diffed == [(first.id, second.id)]
    with sessionmaker(postgres_engine)() as db:
        rows = list(db.scalars(select(ResticSnapshotRow).where(ResticSnapshotRow.machine_id == MACHINE_ID)))
    assert {row.snapshot_id for row in rows} == {first.id, second.id}
    assert all(row.processing_status == "complete" for row in rows)


def test_pending_snapshot_uses_parent_completed_earlier_in_same_run(postgres_engine: Engine) -> None:
    first = _snapshot(1)
    second = _snapshot(2, parent_id=first.id)
    repository = MemoryResticRepository([first, second])

    report = _ingestor(postgres_engine, repository).ingest()

    assert report.snapshots_complete == 2
    assert repository.listed_files == [first.id]
    assert repository.diffed == [(first.id, second.id)]
    with sessionmaker(postgres_engine)() as db:
        second_row = db.get(ResticSnapshotRow, (MACHINE_ID, second.id))
    assert second_row is not None
    assert second_row.comparison_snapshot_id == first.id


def test_inventory_keeps_non_files_and_unclassified_paths_out_of_extraction(postgres_engine: Engine) -> None:
    snapshot = _snapshot(1)
    repository = MemoryResticRepository([snapshot])
    repository.listed_files_by_snapshot[snapshot.id] = [
        ResticFile(path=PATH, file_type="symlink", byte_size=23, modified_at=START),
        ResticFile(path="/other.jsonl", file_type="symlink", byte_size=7, modified_at=None),
        ResticFile(path="/other.txt", file_type="file", byte_size=1, modified_at=None),
    ]

    assert _ingestor(postgres_engine, repository).ingest().snapshots_complete == 1
    assert repository.dumped == []
    with sessionmaker(postgres_engine)() as db:
        rows = {row.path: row for row in db.scalars(select(SnapshotFileRow))}
        assert set(rows) == {PATH, "/other.jsonl"}
        assert rows["/other.jsonl"].status == "unclassified"
        assert rows["/other.jsonl"].session_id is None
        link = rows[PATH]
        assert (link.status, link.file_type, link.byte_size, link.modified_at) == ("not_indexed", "symlink", 23, START)
        assert link.error
        assert link.session_id is not None


def test_diff_imports_question_and_replaced_files_and_keeps_unknown_changes_failed(postgres_engine: Engine) -> None:
    first = _snapshot(1)
    second = _snapshot(2, parent_id=first.id)
    repository = MemoryResticRepository([first, second])
    replaced = "/.claude/projects/project/replaced.jsonl"
    unknown = "/.claude/projects/project/unknown.jsonl"
    repository.diff_changes[(first.id, second.id)] = [
        ResticChange(path=PATH, modifier="?"),
        ResticChange(path=replaced, modifier="-"),
        ResticChange(path=replaced, modifier="+"),
        ResticChange(path=replaced, modifier="+"),
        ResticChange(path=unknown, modifier="X"),
        ResticChange(path="/other.jsonl", modifier="-"),
    ]

    ingestor = _ingestor(postgres_engine, repository)
    for _ in range(2):
        report = ingestor.ingest()
        assert report.files_failed == report.snapshots_incomplete == 1
        assert repository.dumped == [first.id, second.id, second.id]
    with sessionmaker(postgres_engine)() as db:
        rows = db.scalars(select(SnapshotFileRow).where(SnapshotFileRow.snapshot_id == second.id))
        assert {row.path: (row.change_kind, row.status) for row in rows} == {
            PATH: ("?", "complete"),
            replaced: ("-,+", "complete"),
            unknown: ("X", "failed"),
            "/other.jsonl": ("-", "unclassified"),
        }


def test_repeated_ingest_skips_completed_snapshot_work(postgres_engine: Engine) -> None:
    snapshot = _snapshot(1)
    repository = MemoryResticRepository([snapshot])
    ingestor = _ingestor(postgres_engine, repository)

    first_report = ingestor.ingest()
    assert first_report.snapshots_complete == 1
    assert repository.dumped == [snapshot.id]

    with (
        patch.object(ingestor._inventory, "prepare", wraps=ingestor._inventory.prepare) as prepare_snapshot,
        patch.object(
            ingestor._codex_metadata, "process_snapshot", wraps=ingestor._codex_metadata.process_snapshot
        ) as process_metadata,
        patch.object(ingestor, "_process_snapshot", wraps=ingestor._process_snapshot) as process_snapshot,
    ):
        second_report = ingestor.ingest()

    assert second_report.snapshots_complete == 1
    assert prepare_snapshot.call_count == 0
    assert process_snapshot.call_count == 0
    # Keep the latest-snapshot refresh so old metadata observations can still be backfilled.
    assert process_metadata.call_count == 1
    assert process_metadata.call_args_list[0].kwargs == {"refresh_completed": True}
    assert repository.listed_files == [snapshot.id]
    assert repository.dumped == [snapshot.id]


def test_metadata_retry_and_partial_status_are_independent_of_transcript_completion(postgres_engine: Engine) -> None:
    snapshot = _snapshot(1)
    repository = MemoryResticRepository([snapshot])
    ingestor = _ingestor(postgres_engine, repository)
    factory = sessionmaker(postgres_engine)

    assert ingestor.ingest().snapshots_complete == 1
    original_dumps = repository.dumped.copy()

    with factory.begin() as db:
        row = db.get(ResticSnapshotRow, (MACHINE_ID, snapshot.id))
        assert row is not None
        assert row.processing_status == "complete"
        row.codex_metadata_status = "failed"

    with (
        patch.object(
            ingestor._codex_metadata, "process_snapshot", wraps=ingestor._codex_metadata.process_snapshot
        ) as process_metadata,
        patch.object(ingestor, "_process_snapshot", wraps=ingestor._process_snapshot) as process_snapshot,
    ):
        retry_report = ingestor.ingest()

    assert retry_report.snapshots_complete == 1
    assert process_metadata.call_count == 1
    assert process_metadata.call_args_list[0].kwargs == {"refresh_completed": True}
    assert process_snapshot.call_count == 0
    assert repository.dumped == original_dumps
    with factory() as db:
        row = db.get(ResticSnapshotRow, (MACHINE_ID, snapshot.id))
        assert row is not None
        assert row.processing_status == "complete"
        assert row.codex_metadata_status == "complete"

    with factory.begin() as db:
        row = db.get(ResticSnapshotRow, (MACHINE_ID, snapshot.id))
        assert row is not None
        row.codex_metadata_status = "partial"

    with (
        patch.object(
            ingestor._codex_metadata, "process_snapshot", wraps=ingestor._codex_metadata.process_snapshot
        ) as process_metadata,
        patch.object(ingestor, "_process_snapshot", wraps=ingestor._process_snapshot) as process_snapshot,
    ):
        partial_report = ingestor.ingest()

    assert partial_report.snapshots_complete == 1
    assert partial_report.codex_metadata_partial == 1
    assert process_metadata.call_count == 1
    assert process_metadata.call_args_list[0].kwargs == {"refresh_completed": True}
    assert process_snapshot.call_count == 0
    assert repository.dumped == original_dumps


def test_resumed_pending_ledger_retries_oldest_without_reimporting_complete_newer_snapshot(
    postgres_engine: Engine,
) -> None:
    first, second = _snapshot(1), _snapshot(2)
    repository = MemoryResticRepository([first, second])
    ingestor = _ingestor(postgres_engine, repository)

    def fail_oldest_once(snapshot_id: str) -> None:
        if snapshot_id == first.id:
            repository.on_dump = None
            raise OSError("temporary extraction failure")

    repository.on_dump = fail_oldest_once
    first_report = ingestor.ingest()
    assert first_report.snapshots_complete == 1
    assert first_report.snapshots_incomplete == 1
    with sessionmaker(postgres_engine)() as db:
        first_row = db.get(ResticSnapshotRow, (MACHINE_ID, first.id))
        second_row = db.get(ResticSnapshotRow, (MACHINE_ID, second.id))
        assert first_row is not None
        assert first_row.processing_status == "failed"
        assert second_row is not None
        assert second_row.processing_status == "complete"

    second_report = ingestor.ingest()
    assert second_report.snapshots_complete == 2
    assert second_report.snapshots_incomplete == 0
    assert repository.dumped == [first.id, second.id, first.id]
    with sessionmaker(postgres_engine)() as db:
        versions = list(db.scalars(select(FileVersionRow)))
    assert len(versions) == 1
    assert versions[0].first_seen_at == first.captured_at
    assert versions[0].first_snapshot_id == first.id
    assert versions[0].last_seen_at == second.captured_at


def test_pruned_parent_row_is_not_used_as_diff_base(postgres_engine: Engine) -> None:
    first = _snapshot(1)
    second = _snapshot(2, parent_id=first.id)
    repository = MemoryResticRepository([first])
    ingestor = _ingestor(postgres_engine, repository)
    ingestor.ingest()
    with sessionmaker(postgres_engine).begin() as db:
        old_row = db.get(ResticSnapshotRow, (MACHINE_ID, first.id))
        assert old_row is not None
        old_row.processing_status = "failed"
    repository.snapshots = [second]
    report = ingestor.ingest()
    assert report.snapshots_seen == report.snapshots_complete == 1
    assert report.snapshots_incomplete == 0
    assert repository.listed_files == [first.id, second.id]
    assert repository.diffed == []
    with sessionmaker(postgres_engine)() as db:
        row = db.get(ResticSnapshotRow, (MACHINE_ID, second.id))
        file_row = db.get(SnapshotFileRow, (MACHINE_ID, second.id, PATH))
        old_row = db.get(ResticSnapshotRow, (MACHINE_ID, first.id))
    assert old_row is not None
    assert old_row.processing_status == "failed"
    assert row is not None
    assert row.comparison_snapshot_id is None
    assert file_row is not None
    assert file_row.change_kind == "inventory"


def test_modified_file_inherits_version_across_snapshots_without_path_changes(postgres_engine: Engine) -> None:
    snapshots = [
        _snapshot(number, parent_id=f"snapshot-{number - 1}" if number > 1 else None) for number in range(1, 6)
    ]
    repository = MemoryResticRepository(snapshots)
    repository.diff_changes = {
        (snapshots[0].id, snapshots[1].id): [],
        (snapshots[1].id, snapshots[2].id): [],
        (snapshots[2].id, snapshots[3].id): [],
    }
    repository.contents[snapshots[-1].id] = b'{"type":"assistant","message":{"content":"changed"}}\n'

    report = _ingestor(postgres_engine, repository).ingest()
    assert report.files_failed == 0
    with sessionmaker(postgres_engine)() as db:
        first = db.get(SnapshotFileRow, (MACHINE_ID, snapshots[0].id, PATH))
        last = db.get(SnapshotFileRow, (MACHINE_ID, snapshots[-1].id, PATH))
        assert first is not None
        assert last is not None
        assert first.file_version_id is not None
        assert last.file_version_id is not None
        first_version = db.get(FileVersionRow, first.file_version_id)
        last_version = db.get(FileVersionRow, last.file_version_id)
        assert first_version is not None
        assert last_version is not None
        assert last_version.parent_version_id == first_version.id
        assert last_version.shared_prefix_record_count == 0


def test_deleted_file_stops_version_inheritance_across_unchanged_snapshots(postgres_engine: Engine) -> None:
    snapshots = [
        _snapshot(number, parent_id=f"snapshot-{number - 1}" if number > 1 else None) for number in range(1, 5)
    ]
    repository = MemoryResticRepository(snapshots)
    repository.diff_changes = {
        (snapshots[0].id, snapshots[1].id): [ResticChange(path=PATH, modifier="-")],
        (snapshots[1].id, snapshots[2].id): [],
    }
    repository.contents[snapshots[-1].id] = b'{"type":"assistant","message":{"content":"new file"}}\n'

    assert _ingestor(postgres_engine, repository).ingest().files_failed == 0
    with sessionmaker(postgres_engine)() as db:
        last = db.get(SnapshotFileRow, (MACHINE_ID, snapshots[-1].id, PATH))
        assert last is not None
        assert last.file_version_id is not None
        version = db.get(FileVersionRow, last.file_version_id)
        assert version is not None
        assert version.parent_version_id is None


def test_independent_inventory_stops_version_inheritance(postgres_engine: Engine) -> None:
    first = _snapshot(1)
    second = _snapshot(2, parent_id=first.id)
    independent = _snapshot(3)
    fourth = _snapshot(4, parent_id=independent.id)
    repository = MemoryResticRepository([first, second, independent, fourth])
    repository.diff_changes[(first.id, second.id)] = []
    repository.diff_changes[(independent.id, fourth.id)] = [ResticChange(path=PATH, modifier="+")]
    repository.listed_files_by_snapshot[independent.id] = []
    repository.contents[fourth.id] = b'{"type":"assistant","message":{"content":"new file"}}\n'

    assert _ingestor(postgres_engine, repository).ingest().files_failed == 0
    with sessionmaker(postgres_engine)() as db:
        last = db.get(SnapshotFileRow, (MACHINE_ID, fourth.id, PATH))
        assert last is not None
        assert last.file_version_id is not None
        version = db.get(FileVersionRow, last.file_version_id)
        assert version is not None
        assert version.parent_version_id is None


if __name__ == "__main__":
    pytest_bazel.main()
