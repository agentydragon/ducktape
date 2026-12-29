"""Read structured SQLite journal entries for tests and failure diagnostics."""

import sqlite3
from contextlib import closing
from pathlib import Path
from typing import Any

from google.protobuf.json_format import MessageToDict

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


def retained_journals(state_dir: Path) -> dict[str, list[dict[str, Any]]]:
    """Keep each journal's last 512 committed events, even with History ingress fenced."""
    sessions: dict[str, list[dict[str, Any]]] = {}
    for path in (state_dir / "sessions").glob("*/journal.sqlite"):
        with closing(sqlite3.connect(f"{path.as_uri()}?mode=ro", uri=True, timeout=1)) as connection:
            entries = read_entries(connection, tail=512)
        sessions[path.parent.name] = [MessageToDict(entry, preserving_proto_field_name=True) for entry in entries]
    return sessions
