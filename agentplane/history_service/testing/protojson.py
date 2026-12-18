"""Read and write canonical ThreadEntity ProtoJSON from the indexed storage columns."""

from __future__ import annotations

import json
from collections.abc import Mapping
from typing import Any

from google.protobuf.json_format import MessageToDict, ParseDict
from google.protobuf.message import Message

from agentplane.history_service.api.history import history_service_pb2

_VARIANT_BY_KIND = {
    "view_state": "viewState",
    "item": "item",
    "confirmed_input": "confirmedInput",
    "lifecycle": "lifecycle",
    "command": "command",
}


_ROW_FIELDS = (
    "entity_kind",
    "state",
    "thread_id",
    "projection_epoch",
    "entity_id",
    "entity_index",
    "cursor",
    "revision_cursor",
)


def thread_entity_from_record(record: Mapping[str, Any] | object) -> history_service_pb2.ThreadEntity:
    """Parse one stored row or Electric row into its generated, typed entity message."""
    if isinstance(record, Mapping):
        row = {name: record.get(name) for name in _ROW_FIELDS}
    else:
        row = {
            "entity_kind": record.entity_kind,
            "state": record.state,
            "thread_id": record.thread_id,
            "projection_epoch": record.projection_epoch,
            "entity_id": record.entity_id,
            "entity_index": record.entity_index,
            "cursor": record.cursor,
            "revision_cursor": record.revision_cursor,
        }
    entity_kind = str(row["entity_kind"])
    try:
        variant = _VARIANT_BY_KIND[entity_kind]
    except KeyError as error:
        raise ValueError(f"unknown stored ThreadEntity kind {entity_kind!r}") from error

    state = row["state"]
    if isinstance(state, str):
        state = json.loads(state)
    if not isinstance(state, Mapping):
        raise ValueError(f"stored ThreadEntity state must be an object, got {type(state).__name__}")

    proto_json = {
        "sessionId": str(row["thread_id"]),
        "projectionEpoch": str(row["projection_epoch"]),
        "entityId": str(row["entity_id"]),
        "entityIndex": str(row["entity_index"]),
        "cursor": str(row["cursor"]),
        "revisionCursor": str(row["revision_cursor"]),
        variant: state,
    }
    return ParseDict(proto_json, history_service_pb2.ThreadEntity())


def thread_entity_variant(entity: history_service_pb2.ThreadEntity) -> Message:
    """Return the oneof submessage stored in the row's ProtoJSON ``state`` column."""
    variant = entity.WhichOneof("entity")
    if variant == "view_state":
        return entity.view_state
    if variant == "item":
        return entity.item
    if variant == "confirmed_input":
        return entity.confirmed_input
    if variant == "lifecycle":
        return entity.lifecycle
    if variant == "command":
        return entity.command
    raise ValueError("ThreadEntity has no entity variant")


def thread_entity_state_json(entity: history_service_pb2.ThreadEntity) -> dict[str, Any]:
    """Encode only the canonical variant ProtoJSON stored in the indexed row's ``state`` column."""
    return MessageToDict(thread_entity_variant(entity))
