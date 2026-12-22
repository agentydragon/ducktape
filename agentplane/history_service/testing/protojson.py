"""Read and write canonical ThreadEntity binary protobuf from the indexed storage columns."""

from __future__ import annotations

from collections.abc import Mapping
from typing import Any

from google.protobuf.message import Message

from agentplane.history_service.api.history import history_service_pb2


def thread_entity_from_record(record: Mapping[str, Any] | object) -> history_service_pb2.ThreadEntity:
    """Parse one stored row or Electric row into its generated, typed entity message."""

    def get(name: str) -> Any:
        return record[name] if isinstance(record, Mapping) else getattr(record, name)

    entity_kind = str(get("entity_kind"))
    if entity_kind not in ("item", "command", "lifecycle", "confirmed_input", "view_state"):
        raise ValueError(f"unknown stored ThreadEntity kind {entity_kind!r}")
    state = get("state")
    if isinstance(state, str) and state.startswith("\\x"):
        state = bytes.fromhex(state[2:])
    if not isinstance(state, bytes):
        raise ValueError("expected binary entity state")
    entity = history_service_pb2.ThreadEntity(
        session_id=str(get("thread_id")),
        projection_epoch=str(get("projection_epoch")),
        entity_id=str(get("entity_id")),
        entity_index=int(get("entity_index")),
        cursor=int(get("cursor")),
        revision_cursor=int(get("revision_cursor")),
    )
    getattr(entity, entity_kind).ParseFromString(state)
    return entity


def thread_entity_variant(entity: history_service_pb2.ThreadEntity) -> Message:
    """Return the oneof submessage stored in the row's binary protobuf ``state`` column."""
    variant = entity.WhichOneof("entity")
    if variant is None:
        raise ValueError("ThreadEntity has no entity variant")
    value = getattr(entity, variant)
    if not isinstance(value, Message):
        raise TypeError(f"ThreadEntity variant {variant!r} is not a message")
    return value


def thread_entity_state_bytes(entity: history_service_pb2.ThreadEntity) -> bytes:
    return thread_entity_variant(entity).SerializeToString()
