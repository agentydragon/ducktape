"""Runner proxy calls use the fixture SVID and retain exact Sandbox routing."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from types import SimpleNamespace
from typing import cast

import grpc
import pytest
import pytest_bazel
from google.protobuf.message import Message

from agentplane.controlplane.session_dispatcher import client as gateway_client
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.runtime_proxy_metadata import (
    ENVIRONMENT_UID_HEADER,
    INCARNATION_UID_HEADER,
)
from agentplane.env.api import environment_runtime_pb2_grpc
from agentplane.proto import identity_pb2, session_pb2


async def test_runner_proxy_names_the_environment_uid(monkeypatch: pytest.MonkeyPatch) -> None:
    observed: list[tuple[tuple[str, str], ...]] = []

    @asynccontextmanager
    async def fake_dial(_target: str, **_kwargs: object) -> AsyncIterator[grpc.aio.Channel]:
        assert _target == "sessions.test.svc:8080"
        yield cast(grpc.aio.Channel, object())

    async def get_status(_request: Message, **kwargs: object) -> session_pb2.GetStatusResponse:
        observed.append(cast(tuple[tuple[str, str], ...], kwargs["metadata"]))
        return session_pb2.GetStatusResponse()

    monkeypatch.setattr(gateway_client, "dial", fake_dial)
    monkeypatch.setattr(
        environment_runtime_pb2_grpc, "EnvironmentRuntimeStub", lambda _channel: SimpleNamespace(GetStatus=get_status)
    )

    destination = identity_pb2.SandboxDestination(
        target=identity_pb2.EnvironmentTarget(name="sandbox", uid="sandbox-uid")
    )
    client = EnvironmentControlClient(control_target="sessions.test.svc:8080", request_timeout_s=10)
    await client.runner_unary(
        destination,
        lambda stub: stub.GetStatus,
        session_pb2.GetStatusRequest(),
        expected_incarnation_uid="incarnation-uid",
    )

    assert observed == [((ENVIRONMENT_UID_HEADER, "sandbox-uid"), (INCARNATION_UID_HEADER, "incarnation-uid"))]

    destination.target.namespace = "other"
    destination.owner.namespace = "other"
    destination.owner.name = "sandbox"
    await client.runner_unary(destination, lambda stub: stub.GetStatus, session_pb2.GetStatusRequest())
    assert observed[-1] == ((ENVIRONMENT_UID_HEADER, "sandbox-uid"),)
    destination.owner.name = "conflict"
    with pytest.raises(ValueError, match="inconsistent legacy"):
        await client.runner_unary(destination, lambda stub: stub.GetStatus, session_pb2.GetStatusRequest())
    with pytest.raises(ValueError, match="resolved"):
        EnvironmentControlClient(control_target="sessions.{namespace}.svc:8080", request_timeout_s=10)


if __name__ == "__main__":
    pytest_bazel.main()
