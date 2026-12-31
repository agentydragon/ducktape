"""gRPC client for History Service reads, with no Kubernetes fallback."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncGenerator, AsyncIterator, Awaitable, Callable, Collection
from contextlib import aclosing
from types import TracebackType
from typing import Self

import grpc
from google.protobuf import field_mask_pb2
from google.protobuf.message import Message

from agentplane.grpc.calls import ServiceError, dial, raise_status
from agentplane.history_service.api import history_service_pb2, history_service_pb2_grpc
from agentplane.proto import event_log_pb2

# Every `SessionSummary` field, for a selected watch whose caller reads the whole summary.
EVERY_SUMMARY_FIELD: tuple[str, ...] = tuple(
    field.name for field in history_service_pb2.SessionSummary.DESCRIPTOR.fields
)


class HistoryServiceClient:
    def __init__(
        self,
        target: str,
        *,
        request_timeout_s: float,
        channel_credentials: grpc.ChannelCredentials,
        server_name: str | None = None,
    ) -> None:
        self.target = target
        self.request_timeout_s = request_timeout_s
        self.channel_credentials = channel_credentials
        self.server_name = server_name
        self._channel: grpc.aio.Channel | None = None
        self._stub: history_service_pb2_grpc.HistoryServiceAsyncStub | None = None

    @property
    def stub(self) -> history_service_pb2_grpc.HistoryServiceAsyncStub:
        if self._stub is None:
            # A local subchannel pool makes a channel after `redial()` dial anew; from the process-wide
            # pool it would inherit the closed channel's connection.
            self._channel = dial(
                self.target, channel_credentials=self.channel_credentials, server_name=self.server_name
            )
            self._stub = history_service_pb2_grpc.HistoryServiceStub(self._channel)
        return self._stub

    async def unary[T](self, call: Callable[..., Awaitable[T]], request: Message) -> T:
        try:
            return await call(request, timeout=self.request_timeout_s)
        except grpc.aio.AioRpcError as error:
            raise_status(error)

    def new_client(self) -> HistoryServiceClient:
        """Create an independent channel with this client's endpoint and credentials."""
        return HistoryServiceClient(
            self.target,
            request_timeout_s=self.request_timeout_s,
            channel_credentials=self.channel_credentials,
            server_name=self.server_name,
        )

    async def read_session_events(
        self, session_id: str, *, after_cursor: int = 0, limit: int = 128
    ) -> history_service_pb2.ReadSessionEventsResponse:
        if not session_id or after_cursor < 0 or not 1 <= limit <= 1000:
            raise ValueError("invalid session history page")
        return await self.unary(
            self.stub.ReadSessionEvents,
            history_service_pb2.ReadSessionEventsRequest(session_id=session_id, after_cursor=after_cursor, limit=limit),
        )

    async def follow_session(
        self, session_id: str, *, after_cursor: int = 0
    ) -> AsyncGenerator[history_service_pb2.FollowSessionResponse]:
        """Yield committed raw history until the server asks the caller to reconnect."""
        if not session_id or after_cursor < 0:
            raise ValueError("invalid session history cursor")
        request = history_service_pb2.FollowSessionRequest(
            session_id=session_id, after_cursor=after_cursor, follow=True
        )
        call = self.stub.FollowSession(request)
        handshake: float | None = self.request_timeout_s
        try:
            while True:
                try:
                    async with asyncio.timeout(handshake):
                        response = await call.read()
                except grpc.aio.AioRpcError as error:
                    raise_status(error)
                handshake = None
                if response is grpc.aio.EOF:
                    raise ConnectionError("History Service ended the raw history follow without planned renewal")
                assert isinstance(response, history_service_pb2.FollowSessionResponse)
                yield response
                if response.HasField("reconnect_required"):
                    return
        finally:
            call.cancel()

    async def follow_session_entries(
        self, session_id: str, *, after_cursor: int = 0
    ) -> AsyncGenerator[event_log_pb2.EventEntry]:
        """Yield committed raw history entries without end, resuming at the last covered cursor after planned
        renewal and waiting while History has not recorded the Session yet; the caller bounds the wait."""
        cursor = after_cursor
        attached = False
        while True:
            try:
                async with aclosing(self.follow_session(session_id, after_cursor=cursor)) as frames:
                    async for frame in frames:
                        attached = True
                        if frame.HasField("entries"):
                            for entry in frame.entries.entries:
                                yield entry
                            cursor = frame.through_cursor
                        elif frame.HasField("caught_up"):
                            cursor = frame.through_cursor
            except ServiceError as error:
                if error.code != grpc.StatusCode.NOT_FOUND or attached:
                    raise
                await asyncio.sleep(0.2)

    async def get_session_summary(self, session_id: str) -> history_service_pb2.SessionSummary:
        response: history_service_pb2.GetSessionSummaryResponse = await self.unary(
            self.stub.GetSessionSummary, history_service_pb2.GetSessionSummaryRequest(session_id=session_id)
        )
        return response.summary

    async def read_session_view_entities(
        self, request: history_service_pb2.ReadSessionViewEntitiesRequest
    ) -> history_service_pb2.ReadSessionViewEntitiesResponse:
        return await self.unary(self.stub.ReadSessionViewEntities, request)

    async def watch_session_summary(
        self, session_id: str, *, fields: Collection[str]
    ) -> AsyncGenerator[history_service_pb2.SessionSummary | None]:
        """Yield the Session's summary reduced to `fields`, None while History has not recorded it: at the watch's
        opening, then after each change to those fields. Returns at planned renewal; anything else raises."""
        request = history_service_pb2.WatchSessionSummariesRequest(
            selected=history_service_pb2.SelectedSessionSummaries(
                session_ids=[session_id], field_mask=field_mask_pb2.FieldMask(paths=list(fields))
            )
        )
        opened = False
        async for message in self._watch(request):
            match message.WhichOneof("observation"):
                case "upsert":
                    opened = True
                    yield message.upsert
                case "caught_up":
                    if not opened:
                        opened = True
                        yield None
                case "removed":
                    yield None
                case observation:
                    raise ValueError(f"History sent {observation=} on a selected summary watch")

    async def _watch(
        self, request: history_service_pb2.WatchSessionSummariesRequest
    ) -> AsyncIterator[history_service_pb2.WatchSessionSummariesResponse]:
        # A long-lived stream: no call deadline. The server's first frame bounds the handshake,
        # and its lease ends the stream with reconnect_required.
        call = self.stub.WatchSessionSummaries(request)
        handshake: float | None = self.request_timeout_s
        try:
            while True:
                try:
                    async with asyncio.timeout(handshake):
                        message = await call.read()
                except grpc.aio.AioRpcError as error:
                    raise_status(error)
                handshake = None
                if message is grpc.aio.EOF:
                    raise ConnectionError("History Service ended the summary watch without planned renewal")
                assert isinstance(message, history_service_pb2.WatchSessionSummariesResponse)
                if message.HasField("reconnect_required"):
                    return
                yield message
        finally:
            call.cancel()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, tb: TracebackType | None
    ) -> None:
        await self.redial()

    async def redial(self) -> None:
        """Close the open channel; the next call dials a fresh one."""
        if self._channel is not None:
            await self._channel.close()
            self._channel = None
            self._stub = None
