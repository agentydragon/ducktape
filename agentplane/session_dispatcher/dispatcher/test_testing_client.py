"""Native Dispatcher transport works without an integration app or browser session."""

from collections.abc import AsyncIterator
from pathlib import Path
from typing import override

import grpc
import pytest
import pytest_bazel

from agentplane.grpc.calls import ServiceError
from agentplane.grpc.serving import serving
from agentplane.proto import session_pb2
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2, session_dispatcher_pb2_grpc
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient, admitted
from agentplane.testing.tls import issue_leaf, make_ca

# The generated Dispatcher stubs' own pyi chain imports google.protobuf.
# gazelle:include_dep @pypi//protobuf


class Dispatcher(session_dispatcher_pb2_grpc.SessionDispatcherServicer):
    def __init__(self) -> None:
        self.requests: list[session_dispatcher_pb2.SubmitInputRequest] = []
        self.failure: grpc.StatusCode | None = None

    @override
    async def SubmitInput(
        self,
        request: session_dispatcher_pb2.SubmitInputRequest,
        context: grpc.aio.ServicerContext[
            session_dispatcher_pb2.SubmitInputRequest, session_dispatcher_pb2.SubmitInputResponse
        ],
    ) -> session_dispatcher_pb2.SubmitInputResponse:
        self.requests.append(request)
        if self.failure is not None:
            await context.abort(self.failure, "submission outcome unknown")
        return session_dispatcher_pb2.SubmitInputResponse(
            dispatch=session_dispatcher_pb2.Dispatch(
                command_id=request.command_id,
                session_id=request.session_id,
                sandbox="original",
                sandbox_uid=request.expected_sandbox_uid,
                state=session_dispatcher_pb2.DELIVERY_STATE_QUEUED_IN_DISPATCHER,
            )
        )

    @override
    async def GetSession(
        self,
        request: session_dispatcher_pb2.GetSessionRequest,
        context: grpc.aio.ServicerContext[
            session_dispatcher_pb2.GetSessionRequest, session_dispatcher_pb2.GetSessionResponse
        ],
    ) -> session_dispatcher_pb2.GetSessionResponse:
        return session_dispatcher_pb2.GetSessionResponse(
            session=session_dispatcher_pb2.Session(
                session_id=request.session_id,
                status=session_dispatcher_pb2.SessionStatus(
                    materialization=session_dispatcher_pb2.SessionStatus.SESSION_MATERIALIZATION_ACCEPTED
                ),
                placement=session_pb2.SessionPlacement(
                    environment_hosted=session_pb2.EnvironmentHostedPlacement(
                        environment=session_pb2.ExactEnvironment(name="original", uid="original-uid")
                    )
                ),
            )
        )

    @override
    async def WatchDispatches(
        self,
        request: session_dispatcher_pb2.WatchDispatchesRequest,
        context: grpc.aio.ServicerContext[
            session_dispatcher_pb2.WatchDispatchesRequest, session_dispatcher_pb2.WatchDispatchesResponse
        ],
    ) -> AsyncIterator[session_dispatcher_pb2.WatchDispatchesResponse]:
        yield session_dispatcher_pb2.WatchDispatchesResponse(
            dispatch=session_dispatcher_pb2.Dispatch(
                command_id="command",
                session_id="session",
                sandbox="original",
                sandbox_uid="original-uid",
                state=session_dispatcher_pb2.DELIVERY_STATE_RUNNER_ADMITTED,
            )
        )


@pytest.fixture
async def dispatcher() -> AsyncIterator[tuple[Dispatcher, SessionDispatcherClient]]:
    backend = Dispatcher()
    server = grpc.aio.server()
    session_dispatcher_pb2_grpc.add_SessionDispatcherServicer_to_server(backend, server)
    async with (
        serving(server, "127.0.0.1:0", grace_s=0) as port,
        SessionDispatcherClient.connect(f"127.0.0.1:{port}", request_timeout_s=5) as client,
    ):
        yield backend, client


async def test_native_submission_preserves_identity_on_retry(
    dispatcher: tuple[Dispatcher, SessionDispatcherClient],
) -> None:
    backend, client = dispatcher
    session = await client.get_session("session")
    assert (
        session.session_id,
        session.placement.environment_hosted.environment.name,
        session.placement.environment_hosted.environment.uid,
    ) == ("session", "original", "original-uid")
    uid = await client.session_sandbox_uid("session")
    first = await client.submit_input("session", "same-command", uid, "original input")
    retry = await client.submit_input("session", "same-command", uid, "original input")
    assert first == retry
    assert first.state == session_dispatcher_pb2.DELIVERY_STATE_QUEUED_IN_DISPATCHER
    assert (
        backend.requests
        == [
            session_dispatcher_pb2.SubmitInputRequest(
                session_id="session",
                command_id="same-command",
                expected_sandbox_uid="original-uid",
                text="original input",
            )
        ]
        * 2
    )


async def test_empty_uid_cannot_turn_a_pinned_submission_into_an_unconditional_one(
    dispatcher: tuple[Dispatcher, SessionDispatcherClient],
) -> None:
    backend, client = dispatcher
    with pytest.raises(ValueError, match="pinned Sandbox UID"):
        await client.submit_input("session", "command", "", "input")
    assert not backend.requests


async def test_native_submission_does_not_automatically_retry_an_unknown_outcome(
    dispatcher: tuple[Dispatcher, SessionDispatcherClient],
) -> None:
    backend, client = dispatcher
    backend.failure = grpc.StatusCode.UNAVAILABLE
    with pytest.raises(ServiceError, match="submission outcome unknown") as caught:
        await client.submit_input("session", "same-command", "original-uid", "original input")
    assert caught.value.code == grpc.StatusCode.UNAVAILABLE
    assert len(backend.requests) == 1


async def test_admitted_returns_the_dispatch_once_its_runner_admitted_it(
    dispatcher: tuple[Dispatcher, SessionDispatcherClient],
) -> None:
    _, client = dispatcher
    dispatch = session_dispatcher_pb2.Dispatch(
        command_id="command", session_id="session", sandbox="original", sandbox_uid="original-uid"
    )
    admitted_dispatch = await admitted(client, dispatch)

    assert admitted_dispatch.state == session_dispatcher_pb2.DELIVERY_STATE_RUNNER_ADMITTED


async def test_native_client_verifies_tls_through_a_port_forward(tmp_path: Path) -> None:
    ca = make_ca("test dispatcher CA")
    certificate, key = issue_leaf(ca, "localhost", tmp_path)
    backend = Dispatcher()
    server = grpc.aio.server()
    session_dispatcher_pb2_grpc.add_SessionDispatcherServicer_to_server(backend, server)
    port = server.add_secure_port(
        "127.0.0.1:0", grpc.ssl_server_credentials([(key.read_bytes(), certificate.read_bytes())])
    )
    await server.start()
    try:
        async with SessionDispatcherClient.connect(
            f"127.0.0.1:{port}",
            request_timeout_s=3,
            channel_credentials=grpc.ssl_channel_credentials(root_certificates=ca.cert_pem),
            server_name="localhost",
        ) as client:
            session = await client.get_session("test-session")
        assert session.session_id == "test-session"
    finally:
        await server.stop(grace=0)


if __name__ == "__main__":
    pytest_bazel.main()
