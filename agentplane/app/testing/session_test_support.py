"""HTTP observations and mutations of Sessions through the Go App."""

import asyncio
from uuid import UUID

import httpx

# Generated protobuf type stubs import the runtime descriptors.
# gazelle:include_dep @pypi//protobuf
from agentplane.app.api import app_service_pb2
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import results, rpc_stream
from agentplane.app.testing.models import SessionMetadata
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.testing.retry import assertion_attempts


class SessionHTTP:
    def __init__(self, http: httpx.AsyncClient) -> None:
        self.http = http

    async def wait_for_history(self, session_id: UUID) -> None:
        """Wait until History has a summary for this Session, without assuming App metadata exists."""
        async for attempt in assertion_attempts(timeout=15, interval=0.05):
            with attempt:
                summary = await rpc(
                    self.http,
                    "history",
                    "GetSessionSummary",
                    history_service_pb2.GetSessionSummaryRequest(session_id=str(session_id)),
                )
                assert summary.status_code == 200, summary.text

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
        async with asyncio.timeout(15), rpc_stream(self.http, "app", "WatchSessionMetadata") as response:
            assert response.status_code == httpx.codes.OK, await response.aread()
            async for frame in results(response):
                if "caughtUp" in frame:
                    return sessions
                sessions.append(SessionMetadata.model_validate(frame["upsert"]))
        raise AssertionError("Session metadata watch ended before caught_up")

    async def list_sessions(self, *, environment: str | None = None) -> list[SessionMetadata]:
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
            history_environment = summary.json()["summary"].get("environmentName")
            if environment is None or history_environment == environment:
                sessions.append(metadata)
        return sessions
