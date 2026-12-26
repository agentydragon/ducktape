"""Migration 0007 drops unchanged Codex title history and rebuilds the candidates."""

# gazelle:include_dep //testing:postgres_fixtures
from datetime import UTC, datetime, timedelta

import pytest_bazel
from sqlalchemy import Engine, insert, select

from ai_session_archive.database import CodexTitleCandidateRow, CodexTitleObservationRow, MachineRow, ResticSnapshotRow
from ai_session_archive.database_migrate import RUNNER
from util.alembic_upgrade import upgrade

pytest_plugins = ["testing.postgres_fixtures"]
START = datetime(2026, 1, 1, tzinfo=UTC)
# (snapshot, codex_metadata_status, {native ID: title}); an absent ID was not in that snapshot's index.
HISTORY = (
    ("s0", "complete", {"a": "First", "b": "Other"}),
    ("s1", "complete", {"a": "First"}),
    ("s2", "failed", {"a": "First"}),
    # The first finished snapshot after the failed one keeps every row: a retry of s2 may still change it.
    ("s3", "complete", {"a": "First", "b": "Other"}),
    ("s4", "partial", {"a": "Renamed", "b": "Other"}),
    ("s5", "complete", {"a": "Renamed", "b": "Changed"}),
)


def _snapshot_id(name: str) -> str:
    return name.ljust(64, "0")


def test_keeps_changes_and_full_set_after_unfinished(empty_postgres_url: str, empty_postgres_engine: Engine) -> None:
    with empty_postgres_engine.connect() as connection, connection.begin():
        upgrade(connection, RUNNER.migrations_dir, "0006_file_version_imports")
        connection.execute(
            insert(MachineRow), [{"id": machine, "display_name": machine} for machine in ("host", "other")]
        )
        connection.execute(
            insert(ResticSnapshotRow),
            [
                {
                    "machine_id": "host",
                    "snapshot_id": _snapshot_id(name),
                    "captured_at": START + timedelta(minutes=minute),
                    "paths": [],
                    "codex_metadata_status": status,
                }
                for minute, (name, status, _) in enumerate(HISTORY)
            ]
            + [
                {
                    "machine_id": "other",
                    "snapshot_id": _snapshot_id(name),
                    "captured_at": START,
                    "paths": [],
                    "codex_metadata_status": "complete",
                }
                for name in ("o0", "o1")
            ],
        )
        connection.execute(
            insert(CodexTitleObservationRow),
            [
                {
                    "machine_id": "host",
                    "snapshot_id": _snapshot_id(name),
                    "native_session_id": native,
                    "source_path": f"/.codex/sessions/{native}.jsonl",
                    "title": title,
                    "title_source": "session_index",
                    "session_kind": "main",
                }
                for name, _, titles in HISTORY
                for native, title in titles.items()
            ]
            # Same native ID on another machine: compared only within its machine.
            + [
                {
                    "machine_id": "other",
                    "snapshot_id": _snapshot_id(name),
                    "native_session_id": "a",
                    "source_path": "/.codex/sessions/a.jsonl",
                    "title": "Renamed",
                    "title_source": "session_index",
                    "session_kind": "main",
                }
                for name in ("o0", "o1")
            ],
        )

    RUNNER.apply(empty_postgres_url)

    with empty_postgres_engine.connect() as connection:
        kept = {
            (row.machine_id, row.snapshot_id[:2], row.native_session_id)
            for row in connection.execute(select(CodexTitleObservationRow))
        }
        candidates = {
            (row.machine_id, row.native_session_id, row.field): (row.snapshot_id[:2], row.value)
            for row in connection.execute(select(CodexTitleCandidateRow))
        }
    assert kept == {
        ("host", "s0", "a"),
        ("host", "s0", "b"),
        ("host", "s3", "a"),
        ("host", "s3", "b"),
        ("host", "s4", "a"),
        ("host", "s5", "b"),
        ("other", "o0", "a"),
    }
    assert candidates == {
        ("host", "a", "title"): ("s4", "Renamed"),
        ("host", "a", "session_kind"): ("s4", "main"),
        ("host", "b", "title"): ("s5", "Changed"),
        ("host", "b", "session_kind"): ("s5", "main"),
        ("other", "a", "title"): ("o0", "Renamed"),
        ("other", "a", "session_kind"): ("o0", "main"),
    }


if __name__ == "__main__":
    pytest_bazel.main()
