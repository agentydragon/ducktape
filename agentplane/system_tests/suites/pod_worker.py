"""One sequential Pod case worker and its reusable Environment."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass, field
from uuid import uuid4

from google.protobuf.json_format import MessageToDict

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver import scenario
from agentplane.system_tests.driver.cleanup import close_resources, finish_cleanup, resource_scope
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.tracing import tracer
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# Generated EnvironmentDescriptor interfaces import protobuf stubs.
# gazelle:include_dep @pypi//protobuf


@dataclass(frozen=True)
class EnvironmentCase:
    client: Client
    environment: environment_service_pb2.EnvironmentDescriptor


@dataclass(frozen=True)
class FreshCase:
    client: Client
    environments: Environments


async def _snapshot(client: Client, uid: str) -> None:
    # The Runtime and History can fail independently. Keep partial results from either.
    sessions: list[dict[str, object]] = []
    evidence: dict[str, object] = {"environment_uid": uid, "sessions": sessions}

    async def runtime() -> None:
        async with asyncio.timeout(10):
            status = await client.runtime_diagnostics(identity_pb2.EnvironmentTarget(uid=uid))
            evidence["runtime"] = MessageToDict(status, preserving_proto_field_name=True)

    async def views() -> None:
        async with asyncio.timeout(10):
            async for view in client.session_views(environment_uid=uid):
                # Keep each view even if reading the next Session times out.
                row = view.model_dump(mode="json")
                sessions.append(row)

    results = await asyncio.gather(runtime(), views(), return_exceptions=True)
    for source, result in zip(("runtime", "sessions"), results, strict=True):
        if isinstance(result, BaseException):
            evidence[f"{source}_error"] = type(result).__name__
    path = undeclared_outputs_dir() / f"pod-interrupted-{uid}.json"
    path.write_text(json.dumps(evidence, indent=2) + "\n")


@asynccontextmanager
async def _snapshot_on_cancel(client: Client, *, reused_uid: str | None = None) -> AsyncIterator[None]:
    try:
        yield
    except asyncio.CancelledError as error:
        # A case deadline cancels the scenario before asyncio.timeout raises TimeoutError.
        # The worker owns reused Environments through a different client.
        async def capture() -> None:
            async with asyncio.TaskGroup() as group:
                uids = {reused_uid} if reused_uid is not None else client.opened_environment_uids
                for uid in uids:
                    group.create_task(_snapshot(client, uid))

        result = await finish_cleanup(capture())
        result.propagate(error, note="Pod diagnostic capture failed")
        raise


@dataclass
class Worker:
    cluster: Cluster
    base_url: str
    token: str
    scripted: ScriptedUpstream
    dispatcher: SessionDispatcherClient
    _environment: environment_service_pb2.EnvironmentDescriptor | None = field(default=None, init=False)
    _owned: AsyncExitStack = field(default_factory=AsyncExitStack, init=False)

    @classmethod
    @asynccontextmanager
    async def open(
        cls,
        cluster: Cluster,
        base_url: str,
        token: str,
        scripted: ScriptedUpstream,
        dispatcher: SessionDispatcherClient,
    ) -> AsyncIterator[Worker]:
        async with AsyncExitStack() as cleanup:
            worker = cls(cluster, base_url, token, scripted, dispatcher)
            cleanup.push_async_callback(worker.discard)
            yield worker

    async def discard(self, error: BaseException | None = None) -> None:
        self._environment = None
        await close_resources(self._owned.pop_all(), error)

    @asynccontextmanager
    async def reused_environment(self) -> AsyncIterator[EnvironmentCase]:
        try:
            async with (
                scenario.open_resources(self.cluster, self.base_url, self.token, tracer, native_diagnostics=False) as (
                    client,
                    _,
                ),
                self.scripted.case_scope(),
            ):
                if self._environment is None:
                    _, create = await self._owned.enter_async_context(
                        scenario.open_resources(
                            self.cluster, self.base_url, self.token, tracer, native_diagnostics=False
                        )
                    )
                    self._environment = await create(f"systest-protocol-{uuid4().hex[:8]}")
                current = await client.get_environment(self._environment)
                assert current.uid == self._environment.uid
                assert current.kubernetes_diagnostics.HasField("pod")
                assert self._environment.kubernetes_diagnostics.HasField("pod")
                assert current.kubernetes_diagnostics.pod.uid == self._environment.kubernetes_diagnostics.pod.uid, (
                    f"shared runner was replaced: {self._environment.name}"
                )
                async with _snapshot_on_cancel(client, reused_uid=current.uid):
                    yield EnvironmentCase(client, self._environment)
        except BaseException as error:
            await self.discard(error)
            raise

    @asynccontextmanager
    async def fresh_environments(self) -> AsyncIterator[FreshCase]:
        await self.discard()
        async with resource_scope() as owned, self.scripted.case_scope():
            client, create = await owned.enter_async_context(
                scenario.open_resources(self.cluster, self.base_url, self.token, tracer, native_diagnostics=False)
            )
            async with _snapshot_on_cancel(client):
                yield FreshCase(client, create)
