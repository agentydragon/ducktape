"""HTTP observations and mutations of Sessions through the Go App."""

import asyncio
from datetime import UTC
from uuid import UUID

import httpx

# Generated protobuf type stubs import the runtime descriptors.
# gazelle:include_dep @pypi//protobuf
from agentplane.app.api import app_service_pb2
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import data_frames, rpc_stream
from agentplane.app.testing.models import SessionMetadata
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.history_service.api import history_service_pb2


class SessionHTTP:
    def __init__(self, http: httpx.AsyncClient) -> None:
        self.http = http

    async def rename(self, session_id: UUID, name: str) -> None:
        request = app_service_pb2.RenameSessionRequest(session_id=str(session_id), name=name)
        response = await rpc(self.http, "app", "RenameSession", request)
        response.raise_for_status()

    async def archive(self, session_id: UUID) -> None:
        response = await rpc(
            self.http,
            "dispatcher",
            "ArchiveSession",
            session_dispatcher_pb2.ArchiveSessionRequest(session_id=str(session_id)),
        )
        response.raise_for_status()

    async def metadata(self) -> list[SessionMetadata]:
        """App metadata for each Session, newest first: the opening of a fresh metadata watch."""
        sessions: list[SessionMetadata] = []
        request = app_service_pb2.WatchSessionMetadataRequest()
        async with (
            asyncio.timeout(15),
            rpc_stream(self.http, "app", "WatchSessionMetadata", request, binary=True) as response,
        ):
            assert response.status_code == httpx.codes.OK, await response.aread()
            async for data in data_frames(response):
                frame = app_service_pb2.WatchSessionMetadataResponse.FromString(data)
                kind = frame.WhichOneof("frame")
                if kind == "caught_up":
                    return sessions
                assert kind == "upsert", f"Session metadata watch sent {kind!r} before caught_up"
                row = frame.upsert
                assert row.HasField("created_at"), "Session metadata upsert is missing created_at"
                sessions.append(
                    SessionMetadata(
                        session_id=UUID(row.session_id),
                        created_at=row.created_at.ToDatetime(tzinfo=UTC),
                        name=row.name if row.HasField("name") else None,
                    )
                )
        raise AssertionError("Session metadata watch ended before caught_up")

    async def list_sessions(self, *, environment_uid: str | None = None) -> list[SessionMetadata]:
        sessions: list[SessionMetadata] = []
        for metadata in await self.metadata():
            summary = await rpc(
                self.http,
                "history",
                "GetSessionSummary",
                history_service_pb2.GetSessionSummaryRequest(session_id=str(metadata.session_id)),
            )
            if summary.status_code == httpx.codes.NOT_FOUND:
                continue
            summary.raise_for_status()
            if environment_uid is None or summary.json()["summary"].get("environmentUid") == environment_uid:
                sessions.append(metadata)
        return sessions
