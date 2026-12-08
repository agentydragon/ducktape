"""Exercise the SQLite reader used by integration and system tests."""

import sqlite3
from contextlib import closing

import pytest
import pytest_bazel

from agentplane.env.runtime.journal.testing.reader import read_entries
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


if __name__ == "__main__":
    pytest_bazel.main()
