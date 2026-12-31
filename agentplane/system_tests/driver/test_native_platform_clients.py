"""Runner proxy calls use the fixture SVID and retain exact Environment routing."""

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
from agentplane.controlplane.session_dispatcher.runtime_proxy_metadata import INCARNATION_UID_HEADER
from agentplane.env.api import environment_runtime_pb2_grpc
from agentplane.proto import identity_pb2, session_pb2


async def test_runner_proxy_names_the_environment_uid(monkeypatch: pytest.MonkeyPatch) -> None:
    observed: list[tuple[Message, tuple[tuple[str, str], ...]]] = []

    @asynccontextmanager
    async def fake_dial(_target: str, **_kwargs: object) -> AsyncIterator[grpc.aio.Channel]:
        assert _target == "controlplane.test.svc:8080"
        yield cast(grpc.aio.Channel, object())

    async def get_status(request: Message, **kwargs: object) -> session_pb2.GetStatusResponse:
        observed.append((request, cast(tuple[tuple[str, str], ...], kwargs["metadata"])))
        return session_pb2.GetStatusResponse()

    monkeypatch.setattr(gateway_client, "dial", fake_dial)
    monkeypatch.setattr(
        environment_runtime_pb2_grpc, "EnvironmentRuntimeStub", lambda _channel: SimpleNamespace(GetStatus=get_status)
    )

    destination = identity_pb2.EnvironmentDestination(target=identity_pb2.EnvironmentTarget(uid="environment-uid"))
    client = EnvironmentControlClient(control_target="controlplane.test.svc:8080", request_timeout_s=10)
    await client.runner(destination).status()
    routed = session_pb2.GetStatusRequest(environment_uid="environment-uid")
    await client.runner_unary(
        destination, lambda stub: stub.GetStatus, routed, expected_incarnation_uid="incarnation-uid"
    )

    assert observed == [(routed, ()), (routed, ((INCARNATION_UID_HEADER, "incarnation-uid"),))]

    destination.target.namespace = "other"
    with pytest.raises(ValueError, match="exact Environment UID"):
        await client.runner_unary(destination, lambda stub: stub.GetStatus, session_pb2.GetStatusRequest())
    with pytest.raises(ValueError, match="resolved"):
        EnvironmentControlClient(control_target="controlplane.{namespace}.svc:8080", request_timeout_s=10)


if __name__ == "__main__":
    pytest_bazel.main()
