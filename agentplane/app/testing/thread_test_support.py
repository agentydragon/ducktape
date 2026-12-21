"""HTTP observations and mutations of real Go app Threads."""

from uuid import UUID

import httpx
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

# Generated protobuf type stubs import the runtime descriptors.
# gazelle:include_dep @pypi//protobuf
from agentplane.app import app_service_pb2
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.models import ThreadMetadata
from agentplane.history_service.api.history import history_service_pb2
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2


class ThreadHTTP:
    def __init__(self, http: httpx.AsyncClient) -> None:
        self.http = http

    async def wait_for_history(self, thread_id: UUID) -> None:
        """Wait until History has a summary for this Session, without assuming App metadata exists."""
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(15), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                summary = await rpc(
                    self.http,
                    "history",
                    "GetSessionSummary",
                    history_service_pb2.GetSessionSummaryRequest(session_id=str(thread_id)),
                )
                assert summary.status_code == 200, summary.text

    async def rename(self, thread_id: UUID, name: str) -> None:
        request = app_service_pb2.RenameThreadRequest(thread_id=str(thread_id), name=name)
        response = await rpc(self.http, "app", "RenameThread", request)
        response.raise_for_status()

    async def archive(self, thread_id: UUID) -> None:
        response = await rpc(
            self.http,
            "dispatcher",
            "ArchiveSession",
            session_dispatcher_pb2.ArchiveSessionRequest(session_id=str(thread_id)),
        )
        response.raise_for_status()

    async def list_threads(self, *, sandbox: str | None = None) -> list[ThreadMetadata]:
        page_token = ""
        threads: list[ThreadMetadata] = []
        while True:
            response = await rpc(
                self.http,
                "app",
                "ListThreadMetadata",
                app_service_pb2.ListThreadMetadataRequest(limit=200, page_token=page_token),
            )
            response.raise_for_status()
            page = response.json()
            for row in page.get("threads", []):
                metadata = ThreadMetadata.model_validate(row)
                summary = await rpc(
                    self.http,
                    "history",
                    "GetSessionSummary",
                    history_service_pb2.GetSessionSummaryRequest(session_id=str(metadata.thread_id)),
                )
                if summary.status_code == httpx.codes.NOT_FOUND:
                    continue
                summary.raise_for_status()
                history_sandbox = summary.json().get("environmentName")
                if sandbox is None or history_sandbox == sandbox:
                    threads.append(metadata)
            page_token = page.get("nextPageToken", "")
            if not page_token:
                return threads
