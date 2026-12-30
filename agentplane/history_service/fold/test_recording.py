"""What recording a batch writes: the fold's entity rows, their payload bodies, and the evidence
linking an observation to the rows it touched."""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from uuid import UUID, uuid4

import pytest_bazel
from google.protobuf.timestamp_pb2 import Timestamp
from sqlalchemy import select

from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.fold.models import (
    FOLD_EPOCH,
    SessionViewCheckpoint,
    SessionViewEntity,
    SessionViewEvidence,
    SessionViewNativeLink,
    SessionViewPayloadChunk,
    SessionViewPayloadManifest,
)
from agentplane.history_service.testing.history import History
from agentplane.history_service.testing.protojson import session_view_entity_from_record
from agentplane.proto import command_pb2, event_log_pb2, event_pb2, session_pb2

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf


async def view_state(history: History, session_id: UUID) -> tuple[SessionViewCheckpoint, SessionViewEntity]:
    """The Session's checkpoint and its current `view_state` row."""
    async with history.sessions() as session:
        checkpoint = await session.get(SessionViewCheckpoint, session_id)
        assert checkpoint is not None
        view = await session.get(SessionViewEntity, (session_id, checkpoint.projection_epoch, "view_state", "current"))
        assert view is not None
    return checkpoint, view


def operational_state(view: SessionViewEntity) -> history_service_pb2.SessionViewOperational:
    return session_view_entity_from_record(view).view_state.operational


def event_entry(cursor: int, **observation: object) -> event_log_pb2.EventEntry:
    at = Timestamp()
    at.FromDatetime(datetime(2026, 9, 2, 12, 0, tzinfo=UTC) + timedelta(seconds=cursor))
    event = event_pb2.Event(at=at, **observation)  # type: ignore[arg-type]
    return event_log_pb2.EventEntry(
        cursor=cursor, origin=event_log_pb2.EventOrigin(source_id="test-runner", sequence=cursor), event=event
    )


async def open_session(history: History) -> UUID:
    session_id = uuid4()
    await history.open(session_id)
    return session_id


async def test_feed_failure_is_a_synced_operational_state_without_advancing_the_projection(history: History) -> None:
    session_id = await open_session(history)
    attached = session_pb2.Attached(session_id=str(session_id), spec=session_pb2.SessionSpec())
    await history.set_attached(session_id, attached)
    await history.record(session_id, [event_entry(1, harness_started=event_pb2.HarnessStarted())])
    checkpoint_before, view_before = await view_state(history, session_id)
    semantic_revision = (view_before.cursor, view_before.revision_cursor)

    await history.fail_feed(session_id, error="expected runner cursor 2, received 3", error_cursor=3)
    checkpoint_after, view_after = await view_state(history, session_id)
    assert checkpoint_after.through_cursor == checkpoint_before.through_cursor == 1
    assert (view_after.cursor, view_after.revision_cursor) == semantic_revision == (1, 1)
    failed = operational_state(view_after)
    assert failed.status == history_service_pb2.SESSION_VIEW_FEED_STATUS_FAILED
    assert failed.last_verified_cursor == 1
    assert failed.HasField("feed_error")
    assert failed.feed_error.HasField("cursor")
    assert failed.feed_error.cursor == 3
    assert failed.feed_error.message == "expected runner cursor 2, received 3"

    await history.set_attached(
        session_id, session_pb2.Attached(session_id=str(session_id), spec=session_pb2.SessionSpec(), last_cursor=1)
    )
    _, view_reset = await view_state(history, session_id)
    assert (view_reset.cursor, view_reset.revision_cursor) == semantic_revision
    reset = operational_state(view_reset)
    assert reset.status == history_service_pb2.SESSION_VIEW_FEED_STATUS_ACTIVE
    assert reset.last_verified_cursor == 1
    assert not reset.HasField("feed_error")

    await history.fail_feed(session_id, error="projection invariant failed")
    _, unknown_failure = await view_state(history, session_id)
    unknown = operational_state(unknown_failure)
    assert unknown.status == history_service_pb2.SESSION_VIEW_FEED_STATUS_FAILED
    assert unknown.last_verified_cursor == 1
    assert unknown.HasField("feed_error")
    assert not unknown.feed_error.HasField("cursor")
    assert unknown.feed_error.message == "projection invariant failed"


async def test_raw_native_event_and_nul_tool_output_reach_the_persisted_session_payload(history: History) -> None:
    """The fold preserves raw native evidence and arbitrary tool-output bytes represented as text."""
    session_id = await open_session(history)
    output = "before\x00after"
    harness_line = r'{"method":"item/commandExecution/outputDelta","params":{"delta":"before\u0000after"}}'
    native = event_entry(1, native=event_pb2.Native(direction=event_pb2.DIRECTION_FROM_HARNESS, line=harness_line))
    output_delta = event_entry(2, tool_output_delta=event_pb2.ToolOutputDelta(item_id="tool", text=output))
    output_delta.event.source_sequences.append(1)
    await history.record(
        session_id, [native, output_delta, event_entry(3, turn_started=event_pb2.TurnStarted(turn_id="next"))]
    )

    entries = (await history.service.reader.read_session_events(str(session_id), after_cursor=0, limit=10)).entries
    assert [entry.cursor for entry in entries] == [1, 2, 3]
    assert entries[0].event.native.line == harness_line
    assert entries[1].event.tool_output_delta.text == output
    assert entries[1].event.source_sequences == [1]
    assert (await history.service.reader.get_session_summary(str(session_id))).folded_through == 3
    async with history.sessions() as session:
        chunks = (
            await session.scalars(
                select(SessionViewPayloadChunk).where(
                    SessionViewPayloadChunk.session_id == session_id,
                    SessionViewPayloadChunk.owner_id == "tool",
                    SessionViewPayloadChunk.field == "output",
                )
            )
        ).all()
    assert [chunk.content.decode() for chunk in chunks] == [output]


async def test_record_materializes_exact_payload_revisions(history: History) -> None:
    session_id = await open_session(history)
    first = event_entry(1, text_delta=event_pb2.TextDelta(item_id="old", text="hello"))
    first.event.source_sequences.append(9007)
    await history.record(
        session_id, [first, event_entry(2, text_delta=event_pb2.TextDelta(item_id="old", text=" world"))]
    )
    await history.record(session_id, [event_entry(3, text_delta=event_pb2.TextDelta(item_id="old", text="!"))])
    async with history.sessions() as session:
        item = await session.scalar(
            select(SessionViewEntity).where(
                SessionViewEntity.session_id == session_id,
                SessionViewEntity.entity_kind == "item",
                SessionViewEntity.entity_id == "old",
            )
        )
        manifests = (
            await session.scalars(
                select(SessionViewPayloadManifest)
                .where(SessionViewPayloadManifest.session_id == session_id)
                .order_by(SessionViewPayloadManifest.revision_cursor)
            )
        ).all()
        chunks = (
            await session.scalars(
                select(SessionViewPayloadChunk)
                .where(SessionViewPayloadChunk.session_id == session_id)
                .order_by(SessionViewPayloadChunk.chunk_index)
            )
        ).all()
        evidence = (
            await session.scalars(select(SessionViewEvidence).where(SessionViewEvidence.session_id == session_id))
        ).all()
        native_links = (
            await session.scalars(select(SessionViewNativeLink).where(SessionViewNativeLink.session_id == session_id))
        ).all()
    assert item is not None
    text_ref = session_view_entity_from_record(item).item.text_ref
    assert text_ref.projection_epoch == FOLD_EPOCH
    assert text_ref.owner_cursor == 1
    assert text_ref.owner_id == "old"
    assert text_ref.field == history_service_pb2.SESSION_VIEW_PAYLOAD_FIELD_TEXT
    assert text_ref.revision_cursor == 3
    assert text_ref.generation == 1
    # The revision spans both chunks its generation has so far: what a reader may render.
    assert text_ref.chunk_count == 2
    assert [(manifest.revision_cursor, manifest.generation, manifest.chunk_count) for manifest in manifests] == [
        (2, 1, 1),
        (3, 1, 2),
    ]
    assert [chunk.content.decode() for chunk in chunks] == ["hello world", "!"]
    assert {(row.entity_cursor, row.observation_cursor) for row in evidence} == {(1, 1), (1, 2), (1, 3)}
    assert [(row.entity_cursor, row.observation_cursor, row.source_sequence) for row in native_links] == [(1, 1, 9007)]

    await history.record(session_id, [event_entry(4, item_completed=event_pb2.ItemCompleted(item_id="old", text=""))])
    async with history.sessions() as session:
        replacement = await session.scalar(
            select(SessionViewPayloadManifest).where(
                SessionViewPayloadManifest.session_id == session_id, SessionViewPayloadManifest.revision_cursor == 4
            )
        )
        item = await session.scalar(
            select(SessionViewEntity).where(
                SessionViewEntity.session_id == session_id,
                SessionViewEntity.entity_kind == "item",
                SessionViewEntity.entity_id == "old",
            )
        )
    assert replacement is not None
    assert replacement.chunk_count == replacement.content_bytes == 0
    assert item is not None
    text_ref = session_view_entity_from_record(item).item.text_ref
    assert text_ref.generation == text_ref.revision_cursor == 4
    assert text_ref.chunk_count == 0


async def test_a_completion_that_is_the_streamed_text_keeps_the_body_and_stores_nothing(history: History) -> None:
    session_id = await open_session(history)
    await history.record(
        session_id,
        [
            event_entry(1, text_delta=event_pb2.TextDelta(item_id="answer", text="hello")),
            event_entry(2, tool_output_delta=event_pb2.ToolOutputDelta(item_id="tool", text="out")),
        ],
    )
    # The answer's completion compares with a stored chunk and an append in its own batch; the
    # tool's with stored chunks alone.
    await history.record(
        session_id,
        [
            event_entry(3, text_delta=event_pb2.TextDelta(item_id="answer", text=" world")),
            event_entry(4, item_completed=event_pb2.ItemCompleted(item_id="answer", text="hello world")),
            event_entry(
                5,
                item_completed=event_pb2.ItemCompleted(
                    item_id="tool", tool=event_pb2.ToolResult(output="out", succeeded=True)
                ),
            ),
        ],
    )
    async with history.sessions() as session:
        items = {
            row.entity_id: row
            for row in await session.scalars(
                select(SessionViewEntity).where(
                    SessionViewEntity.session_id == session_id, SessionViewEntity.entity_kind == "item"
                )
            )
        }
        chunks = (
            await session.scalars(
                select(SessionViewPayloadChunk)
                .where(SessionViewPayloadChunk.session_id == session_id)
                .order_by(SessionViewPayloadChunk.owner_id, SessionViewPayloadChunk.chunk_index)
            )
        ).all()
    answer = session_view_entity_from_record(items["answer"]).item.text_ref
    tool = session_view_entity_from_record(items["tool"]).item.output_ref
    assert (answer.generation, answer.revision_cursor, answer.chunk_count) == (1, 4, 2)
    assert (tool.generation, tool.revision_cursor, tool.chunk_count) == (2, 5, 1)
    assert [(chunk.owner_id, chunk.generation, chunk.content.decode()) for chunk in chunks] == [
        ("answer", 1, "hello"),
        ("answer", 1, " world"),
        ("tool", 2, "out"),
    ]


async def test_record_projects_confirmed_input_and_parallel_tool_revisions(history: History) -> None:
    session_id = await open_session(history)
    command = command_pb2.Command(command_id="input", submit_input=command_pb2.SubmitInput(text="question"))
    confirmed = event_entry(
        2,
        harness_user_message_confirmed=event_pb2.HarnessUserMessageConfirmed(
            harness_message_id="message", text="question", origin_command_ids=["input"], turn_id="turn"
        ),
    )
    confirmed.event.source_sequences.extend([81, 82])
    await history.record(
        session_id,
        [
            event_entry(1, command_admitted=event_pb2.CommandAdmitted(command=command)),
            confirmed,
            event_entry(3, tool_arguments_delta=event_pb2.ToolArgumentsDelta(item_id="tool-a", partial_json="{")),
        ],
    )
    await history.record(
        session_id,
        [
            event_entry(
                4,
                item_started=event_pb2.ItemStarted(
                    item_id="tool-b", kind=event_pb2.ITEM_KIND_TOOL_CALL, tool_name="later"
                ),
            ),
            event_entry(
                5,
                item_completed=event_pb2.ItemCompleted(
                    item_id="tool-b", tool=event_pb2.ToolResult(output="B", succeeded=True)
                ),
            ),
            event_entry(6, tool_arguments=event_pb2.ToolArguments(item_id="tool-a", arguments_json='{"path":"x"}')),
            event_entry(
                7,
                item_completed=event_pb2.ItemCompleted(
                    item_id="tool-a", tool=event_pb2.ToolResult(output="", succeeded=False)
                ),
            ),
        ],
    )
    async with history.sessions() as session:
        entities = {
            (row.entity_kind, row.entity_id): row
            for row in (
                await session.scalars(select(SessionViewEntity).where(SessionViewEntity.session_id == session_id))
            ).all()
        }
        manifests = (
            await session.scalars(
                select(SessionViewPayloadManifest)
                .where(SessionViewPayloadManifest.session_id == session_id)
                .order_by(SessionViewPayloadManifest.owner_id, SessionViewPayloadManifest.revision_cursor)
            )
        ).all()
    first_row, second_row = entities[("item", "tool-a")], entities[("item", "tool-b")]
    first = session_view_entity_from_record(first_row).item
    second = session_view_entity_from_record(second_row).item
    assert (first_row.cursor, first_row.revision_cursor, second_row.cursor, second_row.revision_cursor) == (3, 7, 4, 5)
    assert first.arguments_ref.revision_cursor == 6
    assert first.output_ref.revision_cursor == 7
    assert first.output_ref.generation == 7
    assert second.output_ref.revision_cursor == 5
    confirmed_entity = session_view_entity_from_record(entities[("confirmed_input", "2")])
    assert confirmed_entity.confirmed_input.input_ref.owner_id == "message"
    assert entities[("command", "input")].pending is False
    command_entity = session_view_entity_from_record(entities[("command", "input")]).command
    assert command_entity.outcome == history_service_pb2.SESSION_VIEW_COMMAND_OUTCOME_EFFECTED
    assert [(manifest.owner_id, manifest.revision_cursor, manifest.chunk_count) for manifest in manifests] == [
        ("input", 1, 1),
        ("message", 2, 1),
        ("tool-a", 3, 1),
        ("tool-a", 6, 1),
        ("tool-a", 7, 0),
        ("tool-b", 5, 1),
    ]


async def test_a_later_batch_touching_a_completed_item_keeps_its_completion(history: History) -> None:
    session_id = await open_session(history)
    await history.record(
        session_id,
        [
            event_entry(1, item_completed=event_pb2.ItemCompleted(item_id="answer", text="done")),
            event_entry(
                2,
                item_completed=event_pb2.ItemCompleted(
                    item_id="tool", tool=event_pb2.ToolResult(output="out", succeeded=False)
                ),
            ),
        ],
    )
    await history.record(
        session_id,
        [
            event_entry(3, text_delta=event_pb2.TextDelta(item_id="answer", text="late")),
            event_entry(4, tool_output_delta=event_pb2.ToolOutputDelta(item_id="tool", text="late")),
        ],
    )
    async with history.sessions() as session:
        rows = await session.scalars(
            select(SessionViewEntity).where(
                SessionViewEntity.session_id == session_id, SessionViewEntity.entity_kind == "item"
            )
        )
        completions = {row.entity_id: (row.revision_cursor, session_view_entity_from_record(row).item) for row in rows}
    assert completions["answer"][0] == 3
    assert completions["answer"][1].WhichOneof("completion") == "text"
    assert completions["tool"][0] == 4
    assert completions["tool"][1].WhichOneof("completion") == "tool"
    assert completions["tool"][1].tool.succeeded is False


async def test_every_row_is_numbered_densely_in_session_order_and_never_renumbered(history: History) -> None:
    """The index is a position in the Session, so it is dense, ordered and fixed once given."""
    session_id = await open_session(history)
    await history.record(
        session_id,
        [
            event_entry(1, harness_started=event_pb2.HarnessStarted(pid=1)),
            event_entry(2, text_delta=event_pb2.TextDelta(item_id="first", text="a")),
            event_entry(3, text_delta=event_pb2.TextDelta(item_id="second", text="b")),
        ],
    )

    async def numbered() -> list[tuple[str, str, int]]:
        async with history.sessions() as session:
            rows = (
                await session.scalars(
                    select(SessionViewEntity)
                    .where(SessionViewEntity.session_id == session_id)
                    .order_by(SessionViewEntity.entity_index)
                )
            ).all()
            return [(row.entity_kind, row.entity_id, row.entity_index) for row in rows]

    first_pass = await numbered()
    # Dense from zero over every kind, the view state included -- a range of the index is every row
    # in that stretch of the Session, not only the rendered ones.
    assert [index for _, _, index in first_pass] == list(range(len(first_pass)))
    assert ("view_state", "current") in [(kind, entity_id) for kind, entity_id, _ in first_pass]
    assert [entity_id for kind, entity_id, _ in first_pass if kind == "item"] == ["first", "second"]

    # A revision keeps its number; a new row takes the next one.
    await history.record(
        session_id,
        [
            event_entry(4, text_delta=event_pb2.TextDelta(item_id="first", text="c")),
            event_entry(5, text_delta=event_pb2.TextDelta(item_id="third", text="d")),
        ],
    )
    after = await numbered()
    positions = {(kind, entity_id): index for kind, entity_id, index in after}
    before = {(kind, entity_id): index for kind, entity_id, index in first_pass}
    assert before.items() <= positions.items()
    assert [index for _, _, index in after] == list(range(len(after)))
    assert positions[("item", "third")] == len(first_pass)


if __name__ == "__main__":
    pytest_bazel.main()
