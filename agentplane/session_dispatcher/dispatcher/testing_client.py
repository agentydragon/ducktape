"""Generated Dispatcher stub with explicit channel credentials and deadline transport."""

from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from typing import Self
from uuid import UUID, uuid4

import grpc
from google.protobuf.message import Message
from opentelemetry.trace.propagation.tracecontext import TraceContextTextMapPropagator
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.grpc.calls import call_unary, dial
from agentplane.proto import identity_pb2, session_pb2
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2, session_dispatcher_pb2_grpc

# gazelle:include_dep @pypi//protobuf


class SessionDispatcherClient:
    """Keep transport concerns beside the generated stub, not RPC business logic."""

    def __init__(self, channel: grpc.aio.Channel, *, request_timeout_s: float) -> None:
        self.stub: session_dispatcher_pb2_grpc.SessionDispatcherAsyncStub = (
            session_dispatcher_pb2_grpc.SessionDispatcherStub(channel)
        )
        self.request_timeout_s = request_timeout_s

    @classmethod
    @asynccontextmanager
    async def connect(
        cls,
        target: str,
        *,
        request_timeout_s: float,
        channel_credentials: grpc.ChannelCredentials | None = None,
        server_name: str | None = None,
    ) -> AsyncIterator[Self]:
        """Own the channel for this client's lifetime; callers select credentials and deadline."""
        async with dial(target, channel_credentials=channel_credentials, server_name=server_name) as channel:
            yield cls(channel, request_timeout_s=request_timeout_s)

    async def unary[ResponseT: Message](self, call: Callable[..., Awaitable[ResponseT]], request: Message) -> ResponseT:
        headers: dict[str, str] = {}
        TraceContextTextMapPropagator().inject(headers)
        return await call_unary(call, request, timeout_s=self.request_timeout_s, metadata=tuple(headers.items()))

    async def submit_input(
        self, session_id: str, command_id: str, sandbox_uid: str, text: str
    ) -> session_dispatcher_pb2.Dispatch:
        """Submit against the caller's pinned Sandbox incarnation; preserve the id on retries."""
        if not sandbox_uid:
            raise ValueError("SubmitInput requires a pinned Sandbox UID")
        response = await self.unary(
            self.stub.SubmitInput,
            session_dispatcher_pb2.SubmitInputRequest(
                session_id=session_id, command_id=command_id, expected_sandbox_uid=sandbox_uid, text=text
            ),
        )
        return response.dispatch

    async def get_session(self, session_id: str) -> session_dispatcher_pb2.Session:
        """Read one current Session by its globally unique ID."""
        response = await self.unary(
            self.stub.GetSession, session_dispatcher_pb2.GetSessionRequest(session_id=session_id)
        )
        return response.session

    async def session_sandbox_uid(self, session_id: str) -> str:
        """Read the Session's immutable destination, never the current Sandbox by name."""
        session = await self.get_session(session_id)
        match session.placement.WhichOneof("kind"):
            case "environment_hosted":
                target = session.placement.environment_hosted.environment
            case "central_sampler_v1":
                target = session.placement.central_sampler_v1.executor_environment
            case _:
                raise ValueError(f"Session {session_id} has no recorded placement")
        if not target.name or not target.uid:
            raise ValueError(f"Session {session_id} has no recorded Sandbox destination")
        return target.uid


async def create_and_wait(
    dispatcher: SessionDispatcherClient,
    spec: session_pb2.SessionSpec,
    identity: identity_pb2.Identity,
    *,
    session_id: str | None = None,
    setup_script: str | None = None,
) -> str:
    """Create once and return the ID after acceptance. Never replay an uncertain mutation."""
    if session_id is None:
        session_id = str(uuid4())
    request = session_dispatcher_pb2.CreateSessionRequest(
        session_id=session_id, spec=spec, identity=identity, setup_script=setup_script
    )
    await dispatcher.unary(dispatcher.stub.CreateSession, request)
    await accepted_session(dispatcher, session_id)
    return session_id


@retry(stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError))
async def accepted_session(
    dispatcher: SessionDispatcherClient, session_id: UUID | str
) -> session_dispatcher_pb2.Session:
    """Return the Session observed as accepted by its placement owner."""
    session = await dispatcher.get_session(str(session_id))
    assert session.status.materialization == session_dispatcher_pb2.SessionStatus.SESSION_MATERIALIZATION_ACCEPTED, (
        session
    )
    return session


async def admitted(
    dispatcher: SessionDispatcherClient, dispatch: session_dispatcher_pb2.Dispatch
) -> session_dispatcher_pb2.Dispatch:
    """`dispatch` once its runner admitted it, as the Dispatcher's watch reports it."""
    stream = dispatcher.stub.WatchDispatches(
        session_dispatcher_pb2.WatchDispatchesRequest(
            filter=session_dispatcher_pb2.DispatchFilter(
                session_id=dispatch.session_id, command_ids=[dispatch.command_id]
            )
        ),
        timeout=30,
    )
    try:
        async for response in stream:
            if not response.HasField("dispatch"):
                continue
            row: session_dispatcher_pb2.Dispatch = response.dispatch
            state = row.state
            if state not in session_dispatcher_pb2.DeliveryState.values():
                state = session_dispatcher_pb2.DELIVERY_STATE_UNKNOWN
            assert state not in {
                session_dispatcher_pb2.DELIVERY_STATE_FAILED,
                session_dispatcher_pb2.DELIVERY_STATE_UNKNOWN,
            }, row
            if state == session_dispatcher_pb2.DELIVERY_STATE_RUNNER_ADMITTED:
                return row
    finally:
        stream.cancel()
    raise AssertionError("the Dispatch watch ended before the runner admitted it")
