"""Reuse an unchanged native Pod for trust probes, discarding it on any failed lease."""

from collections.abc import AsyncIterator, Callable
from contextlib import AbstractAsyncContextManager, AsyncExitStack, asynccontextmanager
from uuid import uuid4

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import POD_TEMPLATE
from agentplane.system_tests.driver.native_environment import native_environment_scope
from agentplane.system_tests.driver.native_platform import NativeEnvironmentClients

# gazelle:include_dep @pypi//protobuf

type Borrow = Callable[[], AbstractAsyncContextManager[environment_service_pb2.EnvironmentDescriptor]]


def _complete_target(view: environment_service_pb2.EnvironmentDescriptor) -> identity_pb2.EnvironmentTarget:
    if not view.name or not view.uid:
        raise RuntimeError("native Environment has no Environment name and UID")
    return identity_pb2.EnvironmentTarget(name=view.name, uid=view.uid)


def _require_healthy_pod(
    view: environment_service_pb2.EnvironmentDescriptor,
    target: identity_pb2.EnvironmentTarget,
    expected_pod_uid: str | None = None,
) -> str:
    if view.name != target.name or view.uid != target.uid:
        raise RuntimeError("native Environment target changed")
    if (
        not view.HasField("observed_state")
        or view.observed_state.operating_mode != environment_service_pb2.OPERATING_MODE_RUNNING
        or not view.observed_state.HasField("readiness")
        or view.observed_state.readiness.state != environment_service_pb2.READINESS_STATE_READY
    ):
        raise RuntimeError("native Environment is not ready")
    if not view.HasField("kubernetes_diagnostics") or not view.kubernetes_diagnostics.HasField("pod"):
        raise RuntimeError("native Environment has no observed Pod")
    pod = view.kubernetes_diagnostics.pod
    if not pod.uid or pod.deleting:
        raise RuntimeError("native Environment Pod is not live")
    if expected_pod_uid is not None and pod.uid != expected_pod_uid:
        raise RuntimeError("native Environment Pod was replaced")
    return pod.uid


@asynccontextmanager
async def shared_pod(cluster: Cluster, platform: NativeEnvironmentClients) -> AsyncIterator[Borrow]:
    owned: environment_service_pb2.EnvironmentDescriptor | None = None
    async with AsyncExitStack() as resources:

        @asynccontextmanager
        async def borrow() -> AsyncIterator[environment_service_pb2.EnvironmentDescriptor]:
            nonlocal owned
            try:
                if owned is None:
                    create = await resources.enter_async_context(native_environment_scope(cluster, platform))
                    owned = await create(f"systest-trust-native-{uuid4().hex[:8]}", template=POD_TEMPLATE)

                target = _complete_target(owned)
                pod_uid = _require_healthy_pod(owned, target)
                observed = await platform.environment.get_environment(target)
                _require_healthy_pod(observed, target, pod_uid)
                await platform.ready_runner(target)
                observed = await platform.environment.get_environment(target)
                _require_healthy_pod(observed, target, pod_uid)
                yield observed
            except BaseException as error:
                owned = None
                await cleanup_without_masking(error, resources.pop_all().aclose)
                raise

        try:
            yield borrow
        except BaseException as error:
            owned = None
            await cleanup_without_masking(error, resources.pop_all().aclose)
            raise
        else:
            owned = None
            await cleanup_without_masking(None, resources.pop_all().aclose)
