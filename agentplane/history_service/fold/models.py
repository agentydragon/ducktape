"""Readers' mirror of the Session fold's projection tables, keyed by public Session ID.

The History Service's Go fold writes the tables and `history_service/migrations` (Goose) owns their schema;
app tests read and seed rows through these classes. The tables carry no foreign key.
"""

from __future__ import annotations

from uuid import UUID

from sqlalchemy import BigInteger, Boolean, CheckConstraint, Index, Text, text
from sqlalchemy.dialects.postgresql import JSON, UUID as PGUUID
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column

# The projection epoch the Go fold stamps its rows with (`FoldEpoch` in `internal/projection/runner.go`).
FOLD_EPOCH = "history-v1"


class Base(DeclarativeBase):
    pass


class SessionViewCheckpoint(Base):
    """One source/epoch-owned materialized prefix for a Session.

    `session_id` alone keys this row, and `History.record` refuses an entry whose
    `origin.source_id` disagrees with the prefix, so this is the one place a Session's runner
    source is stored: every other fold table is scoped by `(session_id, projection_epoch)` and
    reads its source from here.
    """

    __tablename__ = "session_view_checkpoint"
    __table_args__ = (
        CheckConstraint("source_id IS NOT NULL OR through_cursor = 0", name="session_view_checkpoint_source_prefix"),
    )

    session_id: Mapped[UUID] = mapped_column(PGUUID(as_uuid=True), primary_key=True)
    # An admitted empty Session has no Event origin until its first real Event.
    source_id: Mapped[str | None] = mapped_column(Text)
    projection_epoch: Mapped[str] = mapped_column(Text)
    through_cursor: Mapped[int] = mapped_column(BigInteger)


class SessionViewEntity(Base):
    """The mutable current row consumed by the Session view shape."""

    __tablename__ = "session_view_entity"
    __table_args__ = (
        Index("ix_session_view_entity_scope_revision", "session_id", "projection_epoch", "revision_cursor"),
        Index(
            "ix_session_view_entity_scope_cursor",
            "session_id",
            "projection_epoch",
            "cursor",
            "entity_kind",
            "entity_id",
        ),
        Index(
            "ix_session_view_entity_scope_pending_cursor",
            "session_id",
            "projection_epoch",
            "cursor",
            "entity_kind",
            "entity_id",
            postgresql_where=text("pending"),
        ),
        Index(
            "ix_session_view_entity_scope_segment_cursor",
            "session_id",
            "projection_epoch",
            "cursor",
            postgresql_where=text("entity_kind IN ('item', 'confirmed_input', 'lifecycle')"),
        ),
        Index(
            "ix_session_view_entity_scope_entity_index", "session_id", "projection_epoch", "entity_index", unique=True
        ),
    )

    session_id: Mapped[UUID] = mapped_column(PGUUID(as_uuid=True), primary_key=True)
    projection_epoch: Mapped[str] = mapped_column(Text, primary_key=True)
    entity_kind: Mapped[str] = mapped_column(Text, primary_key=True)
    entity_id: Mapped[str] = mapped_column(Text, primary_key=True)
    cursor: Mapped[int] = mapped_column(BigInteger)
    revision_cursor: Mapped[int] = mapped_column(BigInteger)
    pending: Mapped[bool] = mapped_column(Boolean)
    # Binary protobuf for the matching SessionViewEntity oneof submessage.
    state: Mapped[bytes]
    # A dense position in the Session view, assigned once and never revised, over every kind rather than
    # only the rendered ones -- so a range of it is every row in that stretch of the Session view,
    # whatever it is. A cursor cannot stand in: how many rows a cursor range covers
    # depends on how densely a turn packs them, so only an index gives fixed-size pages.
    entity_index: Mapped[int] = mapped_column(BigInteger)


class SessionViewPayloadManifest(Base):
    """An immutable exact field revision; chunks are owned by its generation."""

    __tablename__ = "session_view_payload_manifest"

    session_id: Mapped[UUID] = mapped_column(PGUUID(as_uuid=True), primary_key=True)
    projection_epoch: Mapped[str] = mapped_column(Text, primary_key=True)
    owner_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    owner_id: Mapped[str] = mapped_column(Text, primary_key=True)
    field: Mapped[str] = mapped_column(Text, primary_key=True)
    generation: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    revision_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    chunk_count: Mapped[int] = mapped_column(BigInteger)
    content_bytes: Mapped[int] = mapped_column(BigInteger)


class SessionViewPayloadChunk(Base):
    """A UTF-8 fragment, immutable within a payload generation."""

    __tablename__ = "session_view_payload_chunk"

    session_id: Mapped[UUID] = mapped_column(PGUUID(as_uuid=True), primary_key=True)
    projection_epoch: Mapped[str] = mapped_column(Text, primary_key=True)
    owner_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    owner_id: Mapped[str] = mapped_column(Text, primary_key=True)
    field: Mapped[str] = mapped_column(Text, primary_key=True)
    generation: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    chunk_index: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    # JSON string scalars preserve U+0000 as an escape while decoding back to a string in readers.
    text: Mapped[str] = mapped_column(JSON)


class SessionViewEvidence(Base):
    __tablename__ = "session_view_evidence"

    session_id: Mapped[UUID] = mapped_column(PGUUID(as_uuid=True), primary_key=True)
    projection_epoch: Mapped[str] = mapped_column(Text, primary_key=True)
    entity_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    observation_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)


class SessionViewNativeLink(Base):
    __tablename__ = "session_view_native_link"

    session_id: Mapped[UUID] = mapped_column(PGUUID(as_uuid=True), primary_key=True)
    projection_epoch: Mapped[str] = mapped_column(Text, primary_key=True)
    entity_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    observation_cursor: Mapped[int] = mapped_column(BigInteger, primary_key=True)
    source_sequence: Mapped[int] = mapped_column(BigInteger, primary_key=True)
