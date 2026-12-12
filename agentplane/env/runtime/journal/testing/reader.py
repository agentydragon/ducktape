"""Read structured SQLite journal entries for tests and failure diagnostics."""

import sqlite3

from agentplane.proto import event_log_pb2


def read_entries(connection: sqlite3.Connection, *, tail: int | None = None) -> list[event_log_pb2.EventEntry]:
    """Read all entries, or the last ``tail`` entries, in cursor order."""
    if tail is None:
        rows = connection.execute("SELECT kind, metadata, details FROM event_entry ORDER BY cursor").fetchall()
    else:
        if tail < 1:
            raise ValueError("tail must be positive")
        rows = connection.execute(
            "SELECT kind, metadata, details FROM event_entry ORDER BY cursor DESC LIMIT ?", (tail,)
        ).fetchall()
        rows.reverse()
    entries = []
    for kind, metadata, details in rows:
        entry = event_log_pb2.EventEntry.FromString(metadata)
        field = entry.event.DESCRIPTOR.fields_by_number.get(kind)
        if field is None or field.containing_oneof is None or field.containing_oneof.name != "observation":
            raise ValueError(f"invalid stored event kind {kind}")
        if entry.event.WhichOneof("observation") is not None:
            raise ValueError("event metadata already contains an observation")
        observation = getattr(entry.event, field.name)
        observation.ParseFromString(details)
        observation.SetInParent()
        entries.append(entry)
    return entries
