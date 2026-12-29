"""Shared native Pod leases keep exact identities and discard failed or replaced guests."""

from collections.abc import AsyncIterator
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import cast
from unittest.mock import create_autospec

import pytest
import pytest_bazel

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver import native_pod_pool
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.native_platform import NativeEnvironmentClients

# gazelle:include_dep @pypi//protobuf


def _view(name: str, environment_uid: str, pod_uid: str) -> environment_service_pb2.EnvironmentDescriptor:
    view = environment_service_pb2.EnvironmentDescriptor(name=name, uid=environment_uid)
    view.observed_state.operating_mode = environment_service_pb2.OPERATING_MODE_RUNNING
    view.observed_state.readiness.state = environment_service_pb2.READINESS_STATE_READY
    view.kubernetes_diagnostics.pod.uid = pod_uid
    return view


@dataclass
class _Pool:
    leases: AbstractAsyncContextManager[native_pod_pool.Borrow]
    created: list[environment_service_pb2.EnvironmentDescriptor] = field(default_factory=list)
    deleted: list[str] = field(default_factory=list)
    failure: str | None = None
    fail_cleanup: bool = False


@pytest.fixture
def pool(monkeypatch: pytest.MonkeyPatch) -> _Pool:
    cluster = Cluster(Path("/unused/kubeconfig"), "test", ("kubectl",))
    platform = create_autospec(NativeEnvironmentClients, instance=True)
    # Dataclass fields without defaults are instance attributes, absent from the class autospec.
    platform.environment = create_autospec(EnvironmentServiceClient, instance=True)
    pool = _Pool(native_pod_pool.shared_pod(cluster, cast(NativeEnvironmentClients, platform)))

    @asynccontextmanager
    async def scope(_cluster: Cluster, _platform: NativeEnvironmentClients) -> AsyncIterator[Environments]:
        owned: list[str] = []

        async def create(name: str, *, template: str) -> environment_service_pb2.EnvironmentDescriptor:
            del template
            view = _view(name, f"environment-{len(pool.created)}", f"pod-{len(pool.created)}")
            pool.created.append(view)
            owned.append(view.uid)
            return view

        try:
            yield create
        finally:
            pool.deleted.extend(owned)
            if pool.fail_cleanup:
                raise RuntimeError("cleanup failed")

    async def observed(target: identity_pb2.EnvironmentTarget) -> environment_service_pb2.EnvironmentDescriptor:
        view = next(view for view in pool.created if view.uid == target.uid)
        result = environment_service_pb2.EnvironmentDescriptor()
        result.CopyFrom(view)
        match pool.failure:
            case "target-replaced":
                result.uid = "replacement-uid"
            case "pod-replaced":
                result.kubernetes_diagnostics.pod.uid = "replacement-pod"
            case "not-ready":
                result.observed_state.readiness.state = environment_service_pb2.READINESS_STATE_NOT_READY
            case "pod-deleting":
                result.kubernetes_diagnostics.pod.deleting = True
        return result

    async def ready_runner(_target: identity_pb2.EnvironmentTarget) -> None:
        if pool.failure == "runner-not-ready":
            raise RuntimeError("runner is not ready")
        if pool.failure == "pod-replaced-during-runner-readiness":
            pool.failure = "pod-replaced"

    platform.environment.get_environment.side_effect = observed
    platform.ready_runner.side_effect = ready_runner
    monkeypatch.setattr(native_pod_pool, "native_environment_scope", scope)
    return pool


@pytest.mark.parametrize(
    "failure",
    [
        "body",
        "target-replaced",
        "pod-replaced",
        "not-ready",
        "pod-deleting",
        "runner-not-ready",
        "pod-replaced-during-runner-readiness",
    ],
)
async def test_native_pod_reuses_healthy_guest_and_recreates_after_failed_lease(pool: _Pool, failure: str) -> None:
    async with pool.leases as borrow:
        async with borrow() as first:
            first_uid = first.uid
        async with borrow() as second:
            assert second.uid == first_uid
        assert len(pool.created) == 1

        if failure == "body":
            pool.fail_cleanup = True
            original = AssertionError("trust probe failed")
            with pytest.raises(AssertionError) as raised:
                async with borrow():
                    raise original
            assert raised.value is original
            pool.fail_cleanup = False
        else:
            pool.failure = failure
            with pytest.raises(RuntimeError):
                async with borrow():
                    pytest.fail("an unhealthy lease must not be granted")
            pool.failure = None
        assert pool.deleted == [first_uid]

        async with borrow() as fresh:
            assert fresh.uid != first_uid
    assert pool.deleted == [view.uid for view in pool.created]


async def _finish_scenario(pool: _Pool, error: AssertionError | None = None) -> None:
    async with pool.leases as borrow:
        async with borrow():
            pass
        if error is not None:
            raise error


async def test_outer_failure_remains_primary_when_pool_cleanup_fails(pool: _Pool) -> None:
    pool.fail_cleanup = True
    original = AssertionError("outer scenario failed")
    with pytest.raises(AssertionError) as raised:
        await _finish_scenario(pool, original)
    assert raised.value is original
    assert pool.deleted == [pool.created[0].uid]


async def test_cleanup_failure_alone_fails_the_scenario(pool: _Pool) -> None:
    pool.fail_cleanup = True
    with pytest.raises(RuntimeError, match="cleanup failed"):
        await _finish_scenario(pool)


if __name__ == "__main__":
    pytest_bazel.main()
