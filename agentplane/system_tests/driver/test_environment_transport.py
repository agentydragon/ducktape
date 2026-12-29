"""EnvironmentService transport follows the Controller's SVID-only contract."""

from contextlib import aclosing
from types import SimpleNamespace
from typing import cast
from unittest.mock import AsyncMock, Mock

import grpc
import pytest
import pytest_bazel
from google.protobuf.empty_pb2 import Empty
from google.protobuf.message import Message

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver import environment_transport
from agentplane.system_tests.driver.environment import POD
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient

# The generated service stub's dependency chain needs the protobuf runtime as a direct dependency.
# gazelle:include_dep @pypi//protobuf


class _Stream:
    def __init__(self, frames: list[Message], *, ends_with: grpc.aio.AioRpcError | None = None) -> None:
        self._frames = iter(frames)
        self._ends_with = ends_with
        self.cancelled = False

    def __aiter__(self) -> _Stream:
        return self

    async def __anext__(self) -> Message:
        try:
            return next(self._frames)
        except StopIteration:
            if self._ends_with is not None:
                raise self._ends_with from None
            raise StopAsyncIteration from None

    def cancel(self) -> None:
        self.cancelled = True


async def test_environment_unary_and_watch_send_no_bearer(monkeypatch: pytest.MonkeyPatch) -> None:
    target = identity_pb2.EnvironmentTarget(name="native", uid="environment-uid")
    create = AsyncMock(
        return_value=environment_service_pb2.CreateEnvironmentResponse(name="native", uid="environment-uid")
    )
    stream = _Stream([environment_service_pb2.WatchEnvironmentsResponse(caught_up=Empty())])
    watch = Mock(return_value=stream)
    stub = SimpleNamespace(CreateEnvironment=create, WatchEnvironments=watch)
    monkeypatch.setattr(environment_transport.environment_service_pb2_grpc, "EnvironmentServiceStub", lambda _: stub)

    client = EnvironmentServiceClient(cast(grpc.aio.Channel, object()))

    assert (
        await client.create_environment(
            environment_service_pb2.CreateEnvironmentRequest(
                name="native", spec=POD.spec, acting_identity_uid="b7ffe091-0393-4a82-bfa4-233623c9594d"
            )
        )
        == target
    )
    create_call = create.await_args
    assert create_call is not None
    assert create_call.kwargs["metadata"] == ()

    async with aclosing(client.environment_snapshots()) as snapshots:
        assert await anext(snapshots) == []
    watch_call = watch.call_args
    assert watch_call is not None
    assert watch_call.kwargs["metadata"] == ()
    assert stream.cancelled


async def test_environment_waits_end_at_the_first_match_and_at_not_found(monkeypatch: pytest.MonkeyPatch) -> None:
    target = identity_pb2.EnvironmentTarget(name="watched", uid="environment-uid")

    def update(stop_stage: str) -> environment_service_pb2.WatchEnvironmentResponse:
        return environment_service_pb2.WatchEnvironmentResponse(
            environment=environment_service_pb2.EnvironmentDescriptor(
                name=target.name,
                uid=target.uid,
                observed_state=environment_service_pb2.EnvironmentObservedState(stop_stage=stop_stage),
            )
        )

    gone = grpc.aio.AioRpcError(grpc.StatusCode.NOT_FOUND, grpc.aio.Metadata(), grpc.aio.Metadata(), "gone")
    streams = [_Stream([update("Quiescing"), update("Stopped")]), _Stream([update("Stopped")], ends_with=gone)]
    stub = SimpleNamespace(WatchEnvironment=Mock(side_effect=streams))
    monkeypatch.setattr(environment_transport.environment_service_pb2_grpc, "EnvironmentServiceStub", lambda _: stub)
    client = EnvironmentServiceClient(cast(grpc.aio.Channel, object()))

    stopped = await client.wait_for_environment(
        target, lambda view: view.observed_state.stop_stage == "Stopped", timeout_s=5
    )
    assert stopped.observed_state.stop_stage == "Stopped"
    await client.wait_for_environment_removal(target, timeout_s=5)
    assert all(stream.cancelled for stream in streams)
    for call in stub.WatchEnvironment.call_args_list:
        request = call.args[0]
        assert request.environment_uid == target.uid


if __name__ == "__main__":
    pytest_bazel.main()
