"""Read-only polling operations for the Session Dispatcher API."""

from collections.abc import Callable

from agentplane.controlplane.session_dispatcher.dispatcher.api.session import (
    session_dispatcher_pb2 as pb,
    session_dispatcher_pb2_grpc,
)
from agentplane.testing.retry import assertion_attempts

BOUND_SECONDS = 300
type Dispatcher = session_dispatcher_pb2_grpc.SessionDispatcherAsyncStub


async def session_until(stub: Dispatcher, session: str, predicate: Callable[[pb.Session], bool]) -> pb.Session:
    async for attempt in assertion_attempts(timeout=BOUND_SECONDS, interval=0.1):
        with attempt:
            response = await stub.GetSession(pb.GetSessionRequest(session_id=session), timeout=15)
            assert predicate(response.session), response.session
            return response.session
    raise AssertionError("Session did not reach the expected state")
