"""Shared fixtures and helpers for the AI session archive tests."""

import os
import subprocess
from collections.abc import Callable
from pathlib import Path
from typing import BinaryIO

import pytest
from sqlalchemy.engine import Engine
from sqlalchemy.orm import Session

from ai_session_archive.database_migrate import RUNNER
from ai_session_archive.ingest import ArchiveSource, SnapshotIngestor
from ai_session_archive.restic import (
    ResticChange,
    ResticFile,
    ResticRepository,
    ResticSnapshot,
    find_pinned_restic_binary,
)
from ai_session_archive.source_paths import HarnessRoot


@pytest.fixture
def postgres_engine(empty_postgres_url: str, empty_postgres_engine: Engine) -> Engine:
    RUNNER.apply(empty_postgres_url)
    return empty_postgres_engine


def new_repository(tmp_path: Path) -> tuple[ResticRepository, dict[str, str]]:
    repository_path = tmp_path / "repository"
    environment = {
        **os.environ,
        "HOME": str(tmp_path / "home"),
        "RESTIC_REPOSITORY": str(repository_path),
        "RESTIC_PASSWORD": "test-only-passphrase",
        "RESTIC_CACHE_DIR": str(tmp_path / "restic-cache"),
    }
    Path(environment["HOME"]).mkdir()
    Path(environment["RESTIC_CACHE_DIR"]).mkdir()
    binary = find_pinned_restic_binary()
    subprocess.run([binary, "init"], env=environment, check=True, capture_output=True)
    return ResticRepository(binary=binary, environment=environment), environment


def backup(environment: dict[str, str], *source_paths: Path, force: bool = False, cwd: Path | None = None) -> None:
    arguments = [find_pinned_restic_binary(), "backup"]
    if force:
        arguments.append("--force")
    arguments.extend(("--host", "archive-test", "--", *(str(path) for path in source_paths)))
    subprocess.run(arguments, env=environment, check=True, capture_output=True, cwd=cwd)


def new_ingestor(
    factory: Callable[[], Session], repository: ResticRepository, *roots: HarnessRoot, machine_id: str = "host"
) -> SnapshotIngestor:
    source = ArchiveSource(machine_id=machine_id, display_name="Test host", restic=repository, roots=roots)
    return SnapshotIngestor(factory, source)


TRANSCRIPT_PATH = "/.claude/projects/project/session.jsonl"
DEFAULT_TRANSCRIPT = b'{"type":"user","message":{"content":"same"}}\n'


class MemoryResticRepository(ResticRepository):
    """Claude transcript snapshots with explicit inventory overrides for ledger edge cases."""

    def __init__(self, snapshots: list[ResticSnapshot], contents: bytes = DEFAULT_TRANSCRIPT) -> None:
        super().__init__(binary="unused", environment={})
        self.snapshots: list[ResticSnapshot] = []
        self.listed_files: list[str] = []
        self.diffed: list[tuple[str, str]] = []
        self.dumped: list[str] = []
        self.on_dump: Callable[[str], None] | None = None
        self.contents: dict[str, dict[str, bytes]] = {}
        self.diff_changes: dict[tuple[str, str], list[ResticChange]] = {}
        self.listed_files_by_snapshot: dict[str, list[ResticFile]] = {}
        for snapshot in snapshots:
            self.add_snapshot(snapshot, contents)

    def add_snapshot(self, snapshot: ResticSnapshot, contents: bytes = DEFAULT_TRANSCRIPT) -> None:
        self.snapshots.append(snapshot)
        self.contents[snapshot.id] = {TRANSCRIPT_PATH: contents}

    def list_snapshots(self) -> list[ResticSnapshot]:
        return list(self.snapshots)

    def list_files(self, snapshot_id: str, path: str | None = None) -> list[ResticFile]:
        self.listed_files.append(snapshot_id)
        if snapshot_id in self.listed_files_by_snapshot:
            return self.listed_files_by_snapshot[snapshot_id]
        return [
            ResticFile(path=name, file_type="file", byte_size=len(data), modified_at=None)
            for name, data in self.contents[snapshot_id].items()
            if path is None or name == path
        ]

    def diff_snapshots(self, before_id: str, after_id: str) -> list[ResticChange]:
        self.diffed.append((before_id, after_id))
        return self.diff_changes.get((before_id, after_id), [ResticChange(path=TRANSCRIPT_PATH, modifier="M")])

    def dump_to(self, snapshot_id: str, path: str, destination: BinaryIO) -> None:
        self.dumped.append(snapshot_id)
        if self.on_dump is not None:
            self.on_dump(snapshot_id)
        destination.write(self.contents[snapshot_id][path])
