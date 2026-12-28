"""Ownership behavior for the native Kubernetes Sandbox adapter."""

import asyncio
from typing import cast
from unittest.mock import AsyncMock, create_autospec

import grpc
import pytest
import pytest_bazel

# gazelle:include_dep @pypi//protobuf
from agentplane.grpc.calls import ServiceError
from agentplane.proto.identity_pb2 import EnvironmentTarget
from agentplane.system_tests.driver import central_sampler, environment_cleanup
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient


def _cluster() -> Cluster:
    cluster = create_autospec(Cluster, instance=True)
    cluster.namespace = "test"
    return cast(Cluster, cluster)


def _environment(created: EnvironmentTarget | BaseException) -> EnvironmentServiceClient:
    environment = create_autospec(EnvironmentServiceClient, instance=True)
    if isinstance(created, BaseException):
        environment.create_environment.side_effect = created
    else:
        environment.create_environment.return_value = created
    return cast(EnvironmentServiceClient, environment)


OWNED = EnvironmentTarget(name="owned-sandbox", uid="owned-uid")


@pytest.fixture(autouse=True)
def mock_launch_volumes(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(central_sampler, "prepare_launch_volumes", AsyncMock())


async def test_fresh_identity_can_reach_the_watch_after_initial_refusal(monkeypatch: pytest.MonkeyPatch) -> None:
    environment = _environment(OWNED)
    create = cast(AsyncMock, environment.create_environment)
    create.side_effect = [ServiceError(grpc.StatusCode.INVALID_ARGUMENT, "unknown identity UID"), OWNED]
    identity = {"namespace": "test", "name": "owned-identity", "uid": "identity-uid"}
    monkeypatch.setattr(central_sampler, "create_scenario_identity", AsyncMock(return_value=identity))
    monkeypatch.setattr(central_sampler, "delete_scenario_identity", AsyncMock())
    release = AsyncMock()
    monkeypatch.setattr(environment_cleanup, "delete_environment", release)

    async with central_sampler._owned_native_environment(_cluster(), environment, OWNED.name, "pod") as (target, actor):
        assert target == OWNED
        assert actor.uid == identity["uid"]

    first, second = create.await_args_list
    assert first == second
    assert first.args[0].acting_identity_uid == identity["uid"]
    release.assert_awaited_once_with(environment, OWNED)


@pytest.mark.parametrize(
    "failure",
    [
        TimeoutError("create response was lost"),
        ServiceError(grpc.StatusCode.UNAVAILABLE, "create response was lost"),
        ServiceError(grpc.StatusCode.INVALID_ARGUMENT, "invalid template"),
    ],
)
async def test_other_create_failures_are_not_replayed(monkeypatch: pytest.MonkeyPatch, failure: Exception) -> None:
    cluster = _cluster()
    environment = _environment(failure)
    identity = {"namespace": "test", "name": "owned-identity", "uid": "identity-uid"}
    create_identity = AsyncMock(return_value=identity)
    delete_identity = AsyncMock()
    monkeypatch.setattr(central_sampler, "create_scenario_identity", create_identity)
    monkeypatch.setattr(central_sampler, "delete_scenario_identity", delete_identity)

    with pytest.raises(type(failure)) as caught:
        async with central_sampler._owned_native_environment(cluster, environment, "owned-sandbox", "pod"):
            pytest.fail("an unknown create must not enter the Sandbox scope")

    assert caught.value is failure
    create_identity.assert_awaited_once()
    cast(AsyncMock, environment.create_environment).assert_awaited_once()
    delete_identity.assert_not_awaited()


async def test_acknowledged_native_sandbox_waits_for_release_after_cancellation(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    cluster = _cluster()
    environment = _environment(OWNED)
    identity = {"namespace": "test", "name": "owned-identity", "uid": "identity-uid"}
    delete_identity = AsyncMock()
    monkeypatch.setattr(central_sampler, "create_scenario_identity", AsyncMock(return_value=identity))
    monkeypatch.setattr(central_sampler, "delete_scenario_identity", delete_identity)
    release_started = asyncio.Event()
    allow_release = asyncio.Event()
    released: list[EnvironmentTarget] = []
    events: list[str] = []

    async def release(_environment: EnvironmentServiceClient, target: EnvironmentTarget) -> None:
        released.append(target)
        events.append("sandbox-release-started")
        release_started.set()
        await allow_release.wait()
        events.append("sandbox-released")

    async def delete_identity_after_release(_cluster: Cluster, _identity: object) -> None:
        events.append("identity-deleted")

    delete_identity.side_effect = delete_identity_after_release
    monkeypatch.setattr(environment_cleanup, "delete_environment", release)
    entered = asyncio.Event()

    async def use_sandbox() -> None:
        async with central_sampler._owned_native_environment(cluster, environment, "owned-sandbox", "pod"):
            entered.set()
            await asyncio.Event().wait()

    running = asyncio.create_task(use_sandbox())
    await asyncio.wait_for(entered.wait(), timeout=5)
    running.cancel("scenario cancelled")
    await asyncio.wait_for(release_started.wait(), timeout=5)
    assert not running.done()
    delete_identity.assert_not_awaited()
    allow_release.set()

    with pytest.raises(asyncio.CancelledError, match="scenario cancelled"):
        await running

    assert released == [OWNED]
    assert events == ["sandbox-release-started", "sandbox-released", "identity-deleted"]
    delete_identity.assert_awaited_once_with(cluster, identity)


async def test_native_cleanup_keeps_scenario_failure_and_records_cleanup_failure(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    cluster = _cluster()
    environment = _environment(OWNED)
    identity = {"namespace": "test", "name": "owned-identity", "uid": "identity-uid"}
    events: list[str] = []
    scenario_error = AssertionError("scenario failed")

    async def delete_identity(_cluster: Cluster, _identity: object) -> None:
        events.append("identity-delete")

    async def fail_release(_environment: EnvironmentServiceClient, target: EnvironmentTarget) -> None:
        assert target == OWNED
        events.append("sandbox-release")
        raise RuntimeError("native cleanup failed")

    monkeypatch.setattr(central_sampler, "create_scenario_identity", AsyncMock(return_value=identity))
    monkeypatch.setattr(central_sampler, "delete_scenario_identity", delete_identity)
    monkeypatch.setattr(environment_cleanup, "delete_environment", fail_release)

    with pytest.raises(AssertionError, match="scenario failed") as raised:
        async with central_sampler._owned_native_environment(cluster, environment, "owned-sandbox", "pod"):
            raise scenario_error

    assert raised.value is scenario_error
    assert raised.value.__notes__ == ["Sandbox cleanup also failed (RuntimeError)."]
    assert events == ["sandbox-release", "identity-delete"]


if __name__ == "__main__":
    pytest_bazel.main()
