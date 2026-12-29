"""App-free Environment ownership through the native EnvironmentService."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, aclosing, asynccontextmanager
from types import TracebackType

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.environment_ref import EnvironmentRef
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_READY_SECONDS, POD_TEMPLATE, Environments
from agentplane.system_tests.driver.environment_cleanup import delete_environment
from agentplane.system_tests.driver.environment_ownership import release_owned_environments, remember_environment
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.identity import (
    LAUNCH_DEFAULT_POLICY_SETS,
    create_scenario_identity,
    delete_scenario_identity,
)
from agentplane.system_tests.driver.native_platform import NativeEnvironmentClients
from agentplane.system_tests.driver.tracing import tracer

# gazelle:include_dep @pypi//protobuf


async def wait_until_running(
    environment: EnvironmentServiceClient, target: EnvironmentRef
) -> environment_service_pb2.EnvironmentDescriptor:
    if not target.name or not target.uid:
        raise ValueError("an Environment name and UID are required")
    async with asyncio.timeout(ENVIRONMENT_READY_SECONDS), aclosing(environment.environment_snapshots()) as snapshots:
        async for snapshot in snapshots:
            for view in snapshot:
                if view.name != target.name:
                    continue
                if view.uid != target.uid:
                    raise RuntimeError(f"Environment {target.name} was replaced before Ready")
                if (
                    view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
                    and view.observed_state.HasField("readiness")
                    and view.observed_state.readiness.state == environment_service_pb2.READINESS_STATE_READY
                ):
                    return view
    raise RuntimeError(f"Environment {target.name} inventory ended before Ready")


@asynccontextmanager
async def native_environment_scope(
    cluster: Cluster, platform: NativeEnvironmentClients, *, retain_identities: bool = False
) -> AsyncIterator[Environments]:
    """Own each acknowledged Environment UID before readiness work; retain Identity after uncertain create."""
    async with AsyncExitStack() as identities, AsyncExitStack() as environments:
        owned: list[identity_pb2.EnvironmentTarget] = []
        environments_released = False

        async def release(target: identity_pb2.EnvironmentTarget) -> None:
            await delete_environment(platform.environment, target)

        async def release_owned(
            _exc_type: type[BaseException] | None, exc: BaseException | None, _traceback: TracebackType | None
        ) -> bool:
            async def release_all() -> None:
                nonlocal environments_released
                await release_owned_environments(owned, release)
                environments_released = True

            await cleanup_without_masking(exc, release_all)
            return False

        environments.push_async_exit(release_owned)

        async def create(
            name: str, *, template: str = POD_TEMPLATE, spec: environment_service_pb2.EnvironmentSpec | None = None
        ) -> environment_service_pb2.EnvironmentDescriptor:
            identity = await create_scenario_identity(cluster, name, list(LAUNCH_DEFAULT_POLICY_SETS))
            request = environment_service_pb2.CreateEnvironmentRequest(
                name=name, template="" if spec is not None else template, spec=spec, acting_identity_uid=identity["uid"]
            )
            target = await platform.environment.create_environment(request)
            # Record an acknowledged create before checking any further contract or waiting for Ready.
            remember_environment(owned, target)

            async def delete_identity(
                _exc_type: type[BaseException] | None, exc: BaseException | None, _traceback: TracebackType | None
            ) -> bool:
                if not environments_released:
                    if exc is not None:
                        exc.add_note("Scenario Identity retained because Environment deletion was not confirmed.")
                        return False
                    raise RuntimeError("Scenario Identity cannot be deleted before Environment deletion is confirmed")
                await cleanup_without_masking(exc, lambda: delete_scenario_identity(cluster, identity))
                return False

            # The identity is released only after every Environment that may reference it is gone.
            if not retain_identities:
                identities.push_async_exit(delete_identity)
            if target.name != name:
                raise RuntimeError(f"EnvironmentService created unexpected name {target.name!r} for {name!r}")
            with tracer.start_as_current_span(
                "system_test.environment.ready", attributes={"environment.name": name, "environment.uid": target.uid}
            ):
                view = await wait_until_running(platform.environment, target)
                await platform.ready_runner(target)
            return view

        yield create
