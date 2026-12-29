"""Exercise the SQLite reader used by integration and system tests."""

import sqlite3
from contextlib import closing
from pathlib import Path

import pytest
import pytest_bazel

from agentplane.env.runtime.journal.testing.reader import read_entries, retained_journals
from agentplane.proto import event_log_pb2


def test_reconstructs_observation_and_rejects_unknown_kind() -> None:
    entry = event_log_pb2.EventEntry(cursor=1)
    entry.event.source_sequences.extend([7, 9])
    entry.event.native.line = "retained transcript"
    kind = entry.event.DESCRIPTOR.fields_by_name["native"].number
    details = entry.event.native.SerializeToString()
    metadata = event_log_pb2.EventEntry()
    metadata.CopyFrom(entry)
    metadata.event.ClearField("native")
    with closing(sqlite3.connect(":memory:")) as connection:
        connection.execute(
            "CREATE TABLE event_entry (cursor INTEGER PRIMARY KEY, kind INTEGER, metadata BLOB, details BLOB)"
        )
        connection.execute(
            "INSERT INTO event_entry VALUES (?, ?, ?, ?)", (1, kind, metadata.SerializeToString(), details)
        )
        assert read_entries(connection) == [entry]
        connection.execute("UPDATE event_entry SET kind = ?", (999,))
        with pytest.raises(ValueError, match="invalid stored event kind"):
            read_entries(connection)


def test_capture_retained_journals_while_writer_has_uncommitted_event(tmp_path: Path) -> None:
    state_dir = tmp_path / "state"
    journal = state_dir / "sessions" / "session-1" / "journal.sqlite"
    journal.parent.mkdir(parents=True)
    with closing(sqlite3.connect(journal)) as writer:
        writer.execute(
            "CREATE TABLE event_entry (cursor INTEGER PRIMARY KEY, kind INTEGER NOT NULL, "
            "metadata BLOB NOT NULL, details BLOB NOT NULL)"
        )
        metadata = event_log_pb2.EventEntry()
        metadata.event.SetInParent()
        kind = metadata.event.DESCRIPTOR.fields_by_name["harness_started"].number
        writer.executemany(
            "INSERT INTO event_entry VALUES (?, ?, ?, ?)",
            [
                (cursor, kind, event_log_pb2.EventEntry(cursor=cursor, event=metadata.event).SerializeToString(), b"")
                for cursor in range(1, 601)
            ],
        )
        writer.commit()
        writer.execute(
            "INSERT INTO event_entry VALUES (?, ?, ?, ?)",
            (601, kind, event_log_pb2.EventEntry(cursor=601, event=metadata.event).SerializeToString(), b""),
        )
        captured = retained_journals(state_dir)
        assert [int(entry["cursor"]) for entry in captured["session-1"]] == list(range(89, 601))
        assert all("harness_started" in entry["event"] for entry in captured["session-1"])
        assert writer.in_transaction
        writer.rollback()
        assert writer.execute("SELECT MAX(cursor) FROM event_entry").fetchone() == (600,)


if __name__ == "__main__":
    pytest_bazel.main()
