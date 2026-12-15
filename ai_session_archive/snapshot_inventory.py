"""Restic snapshot discovery and file inventory ledger."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime
from uuid import UUID

from sqlalchemy import select
from sqlalchemy.dialects.postgresql import insert as pg_insert
from sqlalchemy.orm import Session as DbSession

from ai_session_archive.database import ResticSnapshotRow, SessionRow, SnapshotFileRow
from ai_session_archive.restic import ResticFile, ResticRepository, ResticSnapshot
from ai_session_archive.source_paths import HarnessRoot, SourceLocation, classify_source_path
from ai_session_archive.statuses import (
    RETRYABLE_FILES,
    SnapshotFileStatus,
    SnapshotInventoryStatus,
    SnapshotProcessingStatus,
)


@dataclass(frozen=True, slots=True)
class SnapshotInventoryEntry:
    file: ResticFile
    location: SourceLocation | None
    change_kind: str
    status: SnapshotFileStatus
    error: str | None = None


def assert_snapshot_identity(row: ResticSnapshotRow, snapshot: ResticSnapshot) -> None:
    if (
        ResticSnapshot(
            id=row.snapshot_id,
            captured_at=row.captured_at,
            parent_id=row.parent_snapshot_id,
            tree_id=row.tree_id,
            paths=tuple(row.paths),
        )
        != snapshot
    ):
        raise RuntimeError(f"Restic metadata changed for snapshot {snapshot.id}")


def error_text(exc: Exception) -> str:
    message = str(exc).strip() or type(exc).__name__
    return f"{type(exc).__name__}: {message}"[:4000]


@dataclass(frozen=True)
class SnapshotFileIdentity:
    change_kind: str
    file_type: str
    byte_size: int
    modified_at: datetime | None
    session_id: UUID | None


@dataclass(frozen=True)
class PendingFile:
    """Ledger facts that must survive the unlocked Restic dump and parsing steps."""

    machine_id: str
    snapshot: ResticSnapshot
    path: str
    identity: SnapshotFileIdentity
    inventory_status: str
    comparison_snapshot_id: str | None

    def recheck(self, db: DbSession, *, after: str) -> SnapshotFileRow | None:
        locked = lock_pending_file(db, self.machine_id, self.snapshot, self.path)
        if locked is None:
            return None
        current, row = locked
        if current.identity != self.identity:
            raise RuntimeError(f"snapshot file identity changed while {after} {self.path}")
        # A retried inventory may have chosen another diff parent. Leave the file for the next pass.
        if (
            current.inventory_status != self.inventory_status
            or current.comparison_snapshot_id != self.comparison_snapshot_id
        ):
            return None
        return row


def lock_pending_file(
    db: DbSession, machine_id: str, snapshot: ResticSnapshot, path: str
) -> tuple[PendingFile, SnapshotFileRow] | None:
    ledger = db.get(ResticSnapshotRow, (machine_id, snapshot.id), with_for_update=True)
    if ledger is None:
        raise RuntimeError(f"snapshot row disappeared for {snapshot.id}")
    assert_snapshot_identity(ledger, snapshot)
    row = db.get(SnapshotFileRow, (machine_id, snapshot.id, path), with_for_update=True)
    if row is None or row.status not in RETRYABLE_FILES:
        return None
    pending = PendingFile(
        machine_id=machine_id,
        snapshot=snapshot,
        path=path,
        identity=SnapshotFileIdentity(
            change_kind=row.change_kind,
            file_type=row.file_type,
            byte_size=row.byte_size,
            modified_at=row.modified_at,
            session_id=row.session_id,
        ),
        inventory_status=ledger.inventory_status,
        comparison_snapshot_id=ledger.comparison_snapshot_id,
    )
    return pending, row


def _insert_snapshot(db: DbSession, machine_id: str, snapshot: ResticSnapshot) -> None:
    db.execute(
        pg_insert(ResticSnapshotRow)
        .values(
            machine_id=machine_id,
            snapshot_id=snapshot.id,
            captured_at=snapshot.captured_at,
            parent_snapshot_id=snapshot.parent_id,
            tree_id=snapshot.tree_id,
            paths=list(snapshot.paths),
        )
        .on_conflict_do_nothing()
    )


def ensure_snapshot(db: DbSession, machine_id: str, snapshot: ResticSnapshot, *, lock: bool) -> ResticSnapshotRow:
    key = (machine_id, snapshot.id)
    row = db.get(ResticSnapshotRow, key, with_for_update=lock)
    if row is None:
        _insert_snapshot(db, machine_id, snapshot)
        row = db.get(ResticSnapshotRow, key, with_for_update=lock)
        if row is None:
            raise RuntimeError(f"snapshot ledger row disappeared for {snapshot.id}")
    return row


class SnapshotInventory:
    """Discovers snapshots and commits their full or diff-based file inventory."""

    def __init__(
        self,
        session_factory: Callable[[], DbSession],
        machine_id: str,
        restic: ResticRepository,
        roots: tuple[HarnessRoot, ...],
        ensure_session: Callable[[DbSession, SourceLocation], SessionRow],
    ) -> None:
        self._session_factory = session_factory
        self._machine_id = machine_id
        self._restic = restic
        self.roots = tuple(sorted(roots, key=lambda root: len(root.path.parts), reverse=True))
        self._ensure_session = ensure_session

    def discover(self, snapshots: list[ResticSnapshot]) -> None:
        """Commit the complete discovery ledger before potentially long file extraction."""
        with self._session_factory() as db, db.begin():
            existing_ids = set(
                db.scalars(
                    select(ResticSnapshotRow.snapshot_id).where(ResticSnapshotRow.machine_id == self._machine_id)
                )
            )
            for snapshot in snapshots:
                if snapshot.id not in existing_ids:
                    _insert_snapshot(db, self._machine_id, snapshot)
                    existing_ids.add(snapshot.id)

    def states(self, available_snapshot_ids: set[str]) -> dict[str, tuple[str, str, str]]:
        with self._session_factory() as db:
            return {
                snapshot_id: (inventory_status, processing_status, codex_metadata_status)
                for snapshot_id, inventory_status, processing_status, codex_metadata_status in db.execute(
                    select(
                        ResticSnapshotRow.snapshot_id,
                        ResticSnapshotRow.inventory_status,
                        ResticSnapshotRow.processing_status,
                        ResticSnapshotRow.codex_metadata_status,
                    ).where(
                        ResticSnapshotRow.machine_id == self._machine_id,
                        ResticSnapshotRow.snapshot_id.in_(available_snapshot_ids),
                    )
                )
            }

    def all_inventoried_and_processed(self, available_snapshot_ids: set[str]) -> bool:
        return all(
            inventory == SnapshotInventoryStatus.COMPLETE and processing == SnapshotProcessingStatus.COMPLETE
            for inventory, processing, _ in self.states(available_snapshot_ids).values()
        )

    def prepare(self, snapshot: ResticSnapshot, available_snapshot_ids: set[str]) -> None:
        try:
            while True:
                with self._session_factory() as db, db.begin():
                    initial = ensure_snapshot(db, self._machine_id, snapshot, lock=True)
                    assert_snapshot_identity(initial, snapshot)
                    if initial.inventory_status == SnapshotInventoryStatus.COMPLETE:
                        return
                    comparison_snapshot_id = self._usable_parent(db, snapshot, available_snapshot_ids)

                entries = self._read_entries(snapshot.id, comparison_snapshot_id)

                with self._session_factory() as db, db.begin():
                    row = db.get(ResticSnapshotRow, (self._machine_id, snapshot.id), with_for_update=True)
                    if row is None:
                        raise RuntimeError(f"snapshot ledger row disappeared for {snapshot.id}")
                    assert_snapshot_identity(row, snapshot)
                    if row.inventory_status == SnapshotInventoryStatus.COMPLETE:
                        return
                    current_comparison_snapshot_id = self._usable_parent(
                        db, snapshot, available_snapshot_ids, lock=True
                    )
                    if comparison_snapshot_id is not None and current_comparison_snapshot_id != comparison_snapshot_id:
                        # A diff is valid only while its exact parent remains fully processed.
                        # Re-read the snapshot independently if that trust boundary changed.
                        continue

                    row.comparison_snapshot_id = comparison_snapshot_id
                    row.inventory_error = None
                    for entry in entries:
                        file = entry.file
                        if db.get(SnapshotFileRow, (self._machine_id, snapshot.id, file.path)) is not None:
                            continue
                        session_id = self._ensure_session(db, entry.location).id if entry.location is not None else None
                        db.add(
                            SnapshotFileRow(
                                machine_id=self._machine_id,
                                snapshot_id=snapshot.id,
                                path=file.path,
                                session_id=session_id,
                                change_kind=entry.change_kind,
                                file_type=file.file_type,
                                byte_size=file.byte_size,
                                modified_at=file.modified_at,
                                status=entry.status,
                                error=entry.error,
                            )
                        )
                    row.inventory_status = SnapshotInventoryStatus.COMPLETE
                    row.processing_status = SnapshotProcessingStatus.PENDING
                    return
        except Exception as exc:
            self.mark_failed(snapshot, exc)

    def _usable_parent(
        self, db: DbSession, snapshot: ResticSnapshot, available_snapshot_ids: set[str], *, lock: bool = False
    ) -> str | None:
        parent_id = snapshot.parent_id
        if parent_id is None or parent_id not in available_snapshot_ids:
            return None
        parent = db.get(ResticSnapshotRow, (self._machine_id, parent_id), with_for_update=lock)
        if parent is None:
            # A pruned/missing diff base cannot safely seed path state. Inventory this snapshot itself.
            return None
        if (
            parent.inventory_status != SnapshotInventoryStatus.COMPLETE
            or parent.processing_status != SnapshotProcessingStatus.COMPLETE
        ):
            # Work is independent when listed directly; never inherit from an unfinished ledger position.
            return None
        return parent_id

    def _read_entries(self, snapshot_id: str, comparison_snapshot_id: str | None) -> list[SnapshotInventoryEntry]:
        if comparison_snapshot_id is None:
            return [self._entry(file) for file in self._restic.list_files(snapshot_id) if file.path.endswith(".jsonl")]

        combined: dict[str, list[str]] = {}
        for change in self._restic.diff_snapshots(comparison_snapshot_id, snapshot_id):
            if change.path.endswith(".jsonl"):
                combined.setdefault(change.path, []).append(change.modifier)
        # Diffs give paths and modifiers only. Extraction fills in the byte size.
        return [
            self._entry(ResticFile(path=path, file_type="file", byte_size=0, modified_at=None), modifiers)
            for path, modifiers in sorted(combined.items())
        ]

    def _entry(self, file: ResticFile, modifiers: list[str] | None = None) -> SnapshotInventoryEntry:
        change_kind = "inventory" if modifiers is None else ",".join(dict.fromkeys(modifiers))
        location = classify_source_path(file.path, self.roots)
        error = None
        if location is None:
            status = SnapshotFileStatus.UNCLASSIFIED
        elif file.file_type != "file":
            status = SnapshotFileStatus.NOT_INDEXED
            error = f"JSONL path is a {file.file_type}, not a regular file"
        elif change_kind == "-":
            status = SnapshotFileStatus.DELETED
        elif modifiers is not None and any(part not in KNOWN_DIFF_MODIFIERS for part in modifiers):
            status = SnapshotFileStatus.FAILED
            error = f"unrecognized Restic diff modifier: {change_kind}"
        else:
            status = SnapshotFileStatus.PENDING
        return SnapshotInventoryEntry(file=file, location=location, change_kind=change_kind, status=status, error=error)

    def mark_failed(self, snapshot: ResticSnapshot, exc: Exception) -> None:
        with self._session_factory() as db, db.begin():
            row = ensure_snapshot(db, self._machine_id, snapshot, lock=True)
            if row.inventory_status == SnapshotInventoryStatus.COMPLETE:
                return
            row.inventory_status = SnapshotInventoryStatus.FAILED
            row.inventory_error = error_text(exc)
            row.processing_status = SnapshotProcessingStatus.FAILED


KNOWN_DIFF_MODIFIERS = frozenset(("+", "-", "M", "T", "?", "U"))
