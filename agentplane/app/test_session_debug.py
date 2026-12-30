"""Evidence and raw expansion use scoped, keyset reads over actual projected PostgreSQL rows."""

import base64

import httpx
import pytest_bazel

from agentplane.app.testing.connect import rpc
from agentplane.app.testing.go_app import AppProcess
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_source import ENVIRONMENT, SESSION, ReplicationSource
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.history import History
from agentplane.proto import command_pb2, event_pb2

# gazelle:include_dep @pypi//protobuf


# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


async def test_lazy_scoped_evidence_and_native_expansion(
    app: AppProcess,
    store: SessionHTTP,
    event_logs: SessionHistory,
    content: SessionHistory,
    history: History,
    operator_auth: dict[str, str],
) -> None:
    session_id = await event_logs.seed(ENVIRONMENT, SESSION)
    seeded = await event_logs.session_summary(session_id)
    assert seeded is not None
    assert seeded.environment_uid
    source = ReplicationSource(environment_uid=seeded.environment_uid)
    source.append(event_pb2.Event(harness_started=event_pb2.HarnessStarted(pid=123)))
    source.append(event_pb2.Event(turn_started=event_pb2.TurnStarted(turn_id="turn", model="test-model")))
    source.append(event_pb2.Event(native=event_pb2.Native(direction=event_pb2.DIRECTION_FROM_HARNESS, line="first")))
    source.append(
        event_pb2.Event(
            item_started=event_pb2.ItemStarted(item_id="first", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT),
            source_sequences=[3],
        )
    )
    source.append(event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="first", text="Hello")))
    source.append(event_pb2.Event(native=event_pb2.Native(direction=event_pb2.DIRECTION_FROM_HARNESS, line="second")))
    source.append(event_pb2.Event(native=event_pb2.Native(direction=event_pb2.DIRECTION_FROM_HARNESS, line="third")))
    unavailable_sequence = 2**53 + 9
    source.append(
        event_pb2.Event(
            text_delta=event_pb2.TextDelta(item_id="first", text=" world"),
            source_sequences=[6, 7, unavailable_sequence],
        )
    )
    source.append(
        event_pb2.Event(item_started=event_pb2.ItemStarted(item_id="second", kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT))
    )
    await history.set_attached(session_id, source.attached)
    await history.record(session_id, source.entries)
    scope = await content.session_summary(session_id)
    assert scope is not None
    assert scope.HasField("projection_epoch")
    await store.wait_for_history(session_id)

    def entity_key(kind: history_service_pb2.SessionViewEntityKind, entity_id: str) -> history_service_pb2.EntityKey:
        return history_service_pb2.EntityKey(entity_kind=kind, entity_id=entity_id)

    def evidence_request(
        *, entity: history_service_pb2.EntityKey | None = None, after_cursor: int = 0, limit: int = 30, epoch: str = ""
    ) -> history_service_pb2.ReadEntityEvidenceRequest:
        return history_service_pb2.ReadEntityEvidenceRequest(
            session_id=str(session_id),
            projection_epoch=epoch or scope.projection_epoch,
            entity=entity or entity_key(history_service_pb2.SESSION_VIEW_ENTITY_KIND_ITEM, "first"),
            after_cursor=after_cursor,
            limit=limit,
        )

    def frames_request(
        *,
        entity: history_service_pb2.EntityKey | None = None,
        observation_cursor: int = 0,
        after_sequence: int = 0,
        limit: int = 30,
    ) -> history_service_pb2.ReadNativeFramesRequest:
        return history_service_pb2.ReadNativeFramesRequest(
            session_id=str(session_id),
            projection_epoch=scope.projection_epoch,
            entity=entity or entity_key(history_service_pb2.SESSION_VIEW_ENTITY_KIND_ITEM, "first"),
            observation_cursor=observation_cursor,
            after_sequence=after_sequence,
            limit=limit,
        )

    def observations_request(
        *, limit: int = 30, before_cursor: int | None = None, after_cursor: int | None = None
    ) -> history_service_pb2.ReadSessionObservationsRequest:
        request = history_service_pb2.ReadSessionObservationsRequest(session_id=str(session_id), limit=limit)
        if before_cursor is not None:
            request.before_cursor = before_cursor
        if after_cursor is not None:
            request.after_cursor = after_cursor
        return request

    async with httpx.AsyncClient(base_url=app.url) as client:
        denied = await rpc(client, "history", "ReadEntityEvidence", evidence_request(limit=2))
        assert denied.status_code == 401
        first = await rpc(client, "history", "ReadEntityEvidence", evidence_request(limit=2), headers=operator_auth)
        assert first.status_code == 200, first.text
        assert first.json() == {
            "observations": [{"observationCursor": "4", "hasNative": True}, {"observationCursor": "5"}],
            "nextAfterCursor": "5",
        }
        remaining = await rpc(
            client, "history", "ReadEntityEvidence", evidence_request(after_cursor=5, limit=2), headers=operator_auth
        )
        assert remaining.json() == {"observations": [{"observationCursor": "8", "hasNative": True}]}
        # The list response contains neither semantic text nor native packet bodies.
        assert "Hello" not in first.text
        assert "second" not in remaining.text
        frames = await rpc(
            client, "history", "ReadNativeFrames", frames_request(observation_cursor=8, limit=2), headers=operator_auth
        )
        assert frames.status_code == 200, frames.text
        assert frames.json()["nextAfterSequence"] == "7"
        assert [row["entry"]["event"]["native"]["line"] for row in frames.json()["frames"]] == ["second", "third"]
        missing = await rpc(
            client,
            "history",
            "ReadNativeFrames",
            frames_request(observation_cursor=8, after_sequence=7),
            headers=operator_auth,
        )
        assert missing.json()["frames"] == [{"sourceSequence": str(unavailable_sequence)}]
        assert "nextAfterSequence" not in missing.json()
        empty = await rpc(
            client, "history", "ReadNativeFrames", frames_request(observation_cursor=5), headers=operator_auth
        )
        assert empty.json().get("frames", []) == []
        wrong_entity = await rpc(
            client,
            "history",
            "ReadNativeFrames",
            frames_request(
                entity=entity_key(history_service_pb2.SESSION_VIEW_ENTITY_KIND_ITEM, "second"), observation_cursor=8
            ),
            headers=operator_auth,
        )
        assert wrong_entity.status_code == 404
        stale = await rpc(
            client, "history", "ReadEntityEvidence", evidence_request(epoch="stale"), headers=operator_auth
        )
        assert stale.status_code == 400
        lifecycle = await rpc(
            client,
            "history",
            "ReadEntityEvidence",
            evidence_request(entity=entity_key(history_service_pb2.SESSION_VIEW_ENTITY_KIND_LIFECYCLE, "2")),
            headers=operator_auth,
        )
        assert lifecycle.json() == {"observations": [{"observationCursor": "2"}]}
        for limit in (0, 201):
            response = await rpc(
                client, "history", "ReadEntityEvidence", evidence_request(limit=limit), headers=operator_auth
            )
            assert response.status_code == 400

        assert (
            await rpc(client, "history", "ReadSessionObservations", observations_request(limit=3))
        ).status_code == 401
        tail = await rpc(
            client, "history", "ReadSessionObservations", observations_request(limit=3), headers=operator_auth
        )
        assert tail.status_code == 200, tail.text
        assert [row["cursor"] for row in tail.json()["observations"]] == ["7", "8", "9"]
        assert tail.json()["lastCursor"] == "9"
        previous = await rpc(
            client,
            "history",
            "ReadSessionObservations",
            observations_request(before_cursor=7, limit=3),
            headers=operator_auth,
        )
        assert [row["cursor"] for row in previous.json()["observations"]] == ["4", "5", "6"]
        assert previous.json()["lastCursor"] == "9"
        forward = await rpc(
            client,
            "history",
            "ReadSessionObservations",
            observations_request(after_cursor=6, limit=3),
            headers=operator_auth,
        )
        assert [row["cursor"] for row in forward.json()["observations"]] == ["7", "8", "9"]
        between = await rpc(
            client,
            "history",
            "ReadSessionObservations",
            observations_request(after_cursor=3, before_cursor=7),
            headers=operator_auth,
        )
        assert [row["cursor"] for row in between.json()["observations"]] == ["4", "5", "6"]
        first_archive = await rpc(
            client,
            "history",
            "ReadSessionObservations",
            observations_request(after_cursor=0, limit=3),
            headers=operator_auth,
        )
        assert [row["cursor"] for row in first_archive.json()["observations"]] == ["1", "2", "3"]
        empty_archive = await rpc(
            client, "history", "ReadSessionObservations", observations_request(before_cursor=1), headers=operator_auth
        )
        assert empty_archive.json().get("observations", []) == []
        invalid_bounds: tuple[dict[str, object], ...] = (
            {"sessionId": str(session_id), "beforeCursor": "-1"},
            {"sessionId": str(session_id), "beforeCursor": str(2**64)},
            {"sessionId": str(session_id), "limit": 0},
            {"sessionId": str(session_id), "limit": 201},
        )
        for invalid in invalid_bounds:
            response = await rpc(client, "history", "ReadSessionObservations", invalid, headers=operator_auth)
            assert response.status_code == 400

        # These retained observations deliberately have no item/native-evidence association.
        # Chronological debug still reaches their complete original bodies, one expansion at a time:
        # the listing carries identity only, so opening the drawer transfers no entry at all.
        source.append(event_pb2.Event(native=event_pb2.Native(line="unlinked native packet")))
        stderr = "λ" * (1024 * 1024 + 1)
        source.append(event_pb2.Event(harness_stderr=event_pb2.HarnessStderr(data=stderr.encode())))
        source.append(event_pb2.Event(debug_checkpoint=event_pb2.DebugCheckpoint(name="unlinked checkpoint")))
        await history.record(session_id, source.entries[-3:])
        debug_tail = await rpc(
            client, "history", "ReadSessionObservations", observations_request(limit=3), headers=operator_auth
        )
        rows = debug_tail.json()["observations"]
        assert [history_service_pb2.EventKind.Value(row["kind"]) for row in rows] == [
            history_service_pb2.EVENT_KIND_NATIVE,
            history_service_pb2.EVENT_KIND_HARNESS_STDERR,
            history_service_pb2.EVENT_KIND_DEBUG_CHECKPOINT,
        ]
        assert [row["cursor"] for row in rows] == ["10", "11", "12"]
        assert stderr not in debug_tail.text
        entries = []
        for row in rows:
            entry_page = await rpc(
                client,
                "history",
                "ReadSessionEvents",
                history_service_pb2.ReadSessionEventsRequest(
                    session_id=str(session_id), after_cursor=int(row["cursor"]) - 1, limit=1
                ),
                headers=operator_auth,
            )
            assert entry_page.status_code == 200, entry_page.text
            entries.append(entry_page.json()["entries"][0])
        assert [entry["cursor"] for entry in entries] == ["10", "11", "12"]
        assert entries[0]["event"]["native"]["line"] == "unlinked native packet"
        assert base64.b64decode(entries[1]["event"]["harnessStderr"]["data"]).decode() == stderr
        assert entries[2]["event"]["debugCheckpoint"]["name"] == "unlinked checkpoint"
        absent = await rpc(
            client,
            "history",
            "ReadSessionEvents",
            history_service_pb2.ReadSessionEventsRequest(session_id=str(session_id), after_cursor=99998, limit=1),
            headers=operator_auth,
        )
        assert absent.status_code == 400, absent.text

        for command_id in ("failed-debug", "noop-debug"):
            source.append(
                event_pb2.Event(
                    command_admitted=event_pb2.CommandAdmitted(
                        command=command_pb2.Command(
                            command_id=command_id, submit_input=command_pb2.SubmitInput(text="debug")
                        )
                    )
                )
            )
        source.append(
            event_pb2.Event(
                command_failed=event_pb2.CommandFailed(command_id="failed-debug", reason="rejected"),
                source_sequences=[10],
            )
        )
        source.append(
            event_pb2.Event(
                command_noop=event_pb2.CommandNoop(command_id="noop-debug", reason="unchanged"), source_sequences=[6]
            )
        )
        await history.record(session_id, source.entries[-4:])
        for command_id, admission_cursor, outcome_cursor in (("failed-debug", "13", "15"), ("noop-debug", "14", "16")):
            command_entity = entity_key(history_service_pb2.SESSION_VIEW_ENTITY_KIND_COMMAND, command_id)
            command_evidence = await rpc(
                client, "history", "ReadEntityEvidence", evidence_request(entity=command_entity), headers=operator_auth
            )
            assert [row["observationCursor"] for row in command_evidence.json()["observations"]] == [
                admission_cursor,
                outcome_cursor,
            ]
            linked = await rpc(
                client,
                "history",
                "ReadNativeFrames",
                frames_request(entity=command_entity, observation_cursor=int(outcome_cursor)),
                headers=operator_auth,
            )
            assert linked.status_code == 200, linked.text
            assert "entry" in linked.json()["frames"][0]


if __name__ == "__main__":
    pytest_bazel.main()
