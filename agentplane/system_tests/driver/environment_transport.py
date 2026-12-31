"""Native Controller EnvironmentService transport for system-test lifecycle ownership."""

from __future__ import annotations

import asyncio
import functools
from collections.abc import AsyncGenerator, AsyncIterator, Awaitable, Callable
from contextlib import aclosing, asynccontextmanager
from dataclasses import dataclass
from datetime import timedelta
from typing import Self
from uuid import uuid4

import grpc
from google.protobuf.message import Message

from agentplane.controlplane.environments.api import environment_service_pb2, environment_service_pb2_grpc
from agentplane.controlplane.environments.testing.environment_inventory import EnvironmentInventory
from agentplane.controlplane.environments.testing.environment_ref import EnvironmentRef
from agentplane.grpc.calls import call_unary, dial, raise_status
from agentplane.proto import identity_pb2, volume_pb2
from agentplane.system_tests.driver.environment import Backend

RECONNECT_PAUSE_SECONDS = 2.0
REQUEST_TIMEOUT_SECONDS = 30.0
STOPPED_STAGE = "Stopped"


def is_ready(view: environment_service_pb2.EnvironmentDescriptor) -> bool:
    return (
        view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
        and view.observed_state.readiness.state == environment_service_pb2.READINESS_STATE_READY
    )


def is_stopped(view: environment_service_pb2.EnvironmentDescriptor) -> bool:
    return (
        view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
        and view.observed_state.stop_stage == STOPPED_STAGE
    )


@dataclass(frozen=True)
class AttachedVolumes:
    harness_store: environment_service_pb2.Volume
    workspace: environment_service_pb2.Volume


class EnvironmentServiceClient:
    """Keep generated RPCs and complete-target checks at the transport boundary."""

    def __init__(self, channel: grpc.aio.Channel) -> None:
        self.stub = environment_service_pb2_grpc.EnvironmentServiceStub(channel)

    @classmethod
    @asynccontextmanager
    async def connect(
        cls, target: str, *, channel_credentials: grpc.ChannelCredentials, server_name: str
    ) -> AsyncIterator[Self]:
        async with dial(target, channel_credentials=channel_credentials, server_name=server_name) as channel:
            yield cls(channel)

    async def unary[ResponseT: Message](self, call: Callable[..., Awaitable[ResponseT]], request: Message) -> ResponseT:
        # The Service IP can route to a replica that stopped listening until kube-proxy applies the
        # endpoint change (system_tests/deployment/README.md). A refused connection sent no request,
        # so waiting for a connection is safe for every call here.
        return await call_unary(
            functools.partial(call, wait_for_ready=True), request, timeout_s=REQUEST_TIMEOUT_SECONDS
        )

    async def create_storage_pool(self, storage_class: str) -> str:
        """Create a pool scoped to this test cluster, which is destroyed after the suite."""
        name = f"pool-{uuid4()}"
        response = await self.unary(
            self.stub.CreateStoragePool,
            environment_service_pb2.CreateStoragePoolRequest(
                name=name,
                idempotency_key=name,
                spec=environment_service_pb2.StoragePoolSpec(
                    kubernetes=environment_service_pb2.KubernetesStoragePool(storage_class=storage_class)
                ),
            ),
        )
        return response.pool.uid

    async def create_spec(
        self, backend: Backend, *, identity_uid: str, harness_store_uid: str | None = None
    ) -> environment_service_pb2.EnvironmentSpec:
        """`backend` with a new workspace, and a new HarnessStore unless one is given.

        New Volumes belong to the Identity `identity_uid` and stay until the cluster is destroyed."""
        spec = environment_service_pb2.EnvironmentSpec()
        spec.CopyFrom(backend.spec)
        spec.workspace.volume_uid = str(uuid4())
        await self._create_volume(
            spec.workspace.volume_uid,
            identity_uid,
            volume_pb2.VOLUME_PURPOSE_WORKSPACE,
            volume_pb2.VOLUME_LAYOUT_BLOCK_FILESYSTEM
            if spec.HasField("kubernetes_vm")
            else volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE,
            backend.workspace_storage_class,
            backend.workspace_bytes,
        )
        if harness_store_uid is not None:
            spec.harness_store_uid = harness_store_uid
            return spec
        spec.harness_store_uid = str(uuid4())
        await self._create_volume(
            spec.harness_store_uid,
            identity_uid,
            volume_pb2.VOLUME_PURPOSE_HARNESS_STORE,
            volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE,
            "local-path",
            1 << 30,
        )
        return spec

    async def _create_volume(
        self,
        uid: str,
        identity_uid: str,
        purpose: volume_pb2.VolumePurpose,
        layout: volume_pb2.VolumeLayout,
        storage_class: str,
        capacity_bytes: int,
    ) -> None:
        await self.unary(
            self.stub.CreateVolume,
            environment_service_pb2.CreateVolumeRequest(
                uid=uid,
                identity_uid=identity_uid,
                purpose=purpose,
                layout=layout,
                pool_uid=await self.create_storage_pool(storage_class),
                capacity_bytes=capacity_bytes,
            ),
        )

    async def attached_volumes(self, target: EnvironmentRef) -> AttachedVolumes:
        """The Volumes in the Environment's spec, checked to be reserved by it."""
        spec = (await self.get_environment(target)).configuration.spec
        volumes: list[environment_service_pb2.Volume] = []
        for uid in (spec.harness_store_uid, spec.workspace.volume_uid):
            response: environment_service_pb2.GetVolumeResponse = await self.unary(
                self.stub.GetVolume, environment_service_pb2.GetVolumeRequest(uid=uid)
            )
            assert response.volume.uid == uid
            assert response.volume.environment_uid == target.uid
            volumes.append(response.volume)
        harness_store, workspace = volumes
        return AttachedVolumes(harness_store=harness_store, workspace=workspace)

    async def create_environment(
        self, request: environment_service_pb2.CreateEnvironmentRequest
    ) -> identity_pb2.EnvironmentTarget:
        created = await self.unary(self.stub.CreateEnvironment, request)
        target = identity_pb2.EnvironmentTarget(name=created.name, uid=created.uid)
        self._require_target(target)
        return target

    async def find_environment(self, name: str) -> environment_service_pb2.EnvironmentDescriptor | None:
        """Broad inventory includes deleting Environments that GetEnvironmentByName hides."""
        async with aclosing(self.environment_snapshots()) as snapshots:
            return next((item for item in await anext(snapshots) if item.name == name), None)

    async def get_environment(self, target: EnvironmentRef) -> environment_service_pb2.EnvironmentDescriptor:
        requested = self._copy_target(target)
        response: environment_service_pb2.GetEnvironmentResponse = await self.unary(
            self.stub.GetEnvironment,
            environment_service_pb2.GetEnvironmentRequest(environment_uid=self._uid(requested)),
        )
        descriptor = response.environment
        if descriptor.name != requested.name or descriptor.uid != requested.uid:
            raise RuntimeError(f"EnvironmentService returned a different target for {requested}")
        return descriptor

    async def suspend_environment(self, target: EnvironmentRef) -> None:
        await self.unary(
            self.stub.SuspendEnvironment,
            environment_service_pb2.SuspendEnvironmentRequest(environment_uid=self._uid(target)),
        )

    async def resume_environment(self, target: EnvironmentRef) -> environment_service_pb2.ResumeEnvironmentResponse:
        requested = self._copy_target(target)
        response = await self.unary(
            self.stub.ResumeEnvironment,
            environment_service_pb2.ResumeEnvironmentRequest(environment_uid=self._uid(requested)),
        )
        if response.environment_uid != requested.uid or response.outcome not in (
            environment_service_pb2.RESUME_OUTCOME_REQUESTED,
            environment_service_pb2.RESUME_OUTCOME_ALREADY_RUNNING,
        ):
            raise RuntimeError(f"EnvironmentService resume was not accepted for {requested}: {response}")
        return response

    async def delete_environment(self, target: EnvironmentRef) -> None:
        await self.unary(
            self.stub.DeleteEnvironment,
            environment_service_pb2.DeleteEnvironmentRequest(environment_uid=self._uid(target)),
        )

    async def set_environment_idle_suspend(self, target: EnvironmentRef, after: timedelta | None) -> None:
        """Suspend the Environment once its runner has idled for `after`; None clears the policy."""
        request = environment_service_pb2.SetEnvironmentIdleSuspendRequest(environment_uid=self._uid(target))
        if after is not None:
            request.idle_suspend_after.FromTimedelta(after)
        await self.unary(self.stub.SetEnvironmentIdleSuspend, request)

    async def environment_updates(
        self, target: EnvironmentRef
    ) -> AsyncGenerator[environment_service_pb2.EnvironmentDescriptor]:
        """Yield the exact target as it changes and return once it is gone; only UNAVAILABLE reconnects."""
        request = environment_service_pb2.WatchEnvironmentRequest(environment_uid=self._uid(target))
        while True:
            stream = self.stub.WatchEnvironment(request, metadata=())
            try:
                async for response in stream:
                    if response.environment.uid != request.environment_uid:
                        raise RuntimeError("EnvironmentService watch returned a different Environment UID")
                    yield response.environment
            except grpc.aio.AioRpcError as error:
                if error.code() == grpc.StatusCode.NOT_FOUND:
                    return
                if error.code() != grpc.StatusCode.UNAVAILABLE:
                    raise_status(error)
            else:
                raise RuntimeError(f"EnvironmentService watch of {target.name} ended")
            finally:
                stream.cancel()
            await asyncio.sleep(RECONNECT_PAUSE_SECONDS)

    async def wait_for_environment(
        self,
        target: EnvironmentRef,
        predicate: Callable[[environment_service_pb2.EnvironmentDescriptor], bool],
        *,
        timeout_s: float,
    ) -> environment_service_pb2.EnvironmentDescriptor:
        last: environment_service_pb2.EnvironmentDescriptor | None = None
        try:
            async with asyncio.timeout(timeout_s), aclosing(self.environment_updates(target)) as updates:
                async for view in updates:
                    if predicate(view):
                        return view
                    last = view
        except TimeoutError as error:
            error.add_note(f"Last observed state of {target.name}: {None if last is None else last.observed_state}")
            raise
        raise RuntimeError(f"Environment {target.name} was deleted while waiting")

    async def wait_for_environment_removal(self, target: EnvironmentRef, *, timeout_s: float) -> None:
        async with asyncio.timeout(timeout_s), aclosing(self.environment_updates(target)) as updates:
            async for _ in updates:
                pass

    async def environment_snapshots(self) -> AsyncGenerator[list[environment_service_pb2.EnvironmentDescriptor]]:
        """Yield complete inventories; only UNAVAILABLE reconnects into a fresh snapshot."""
        while True:
            inventory = EnvironmentInventory()
            reconnect = False
            stream = self.stub.WatchEnvironments(environment_service_pb2.WatchEnvironmentsRequest(), metadata=())
            try:
                async for frame in stream:
                    if (environments := inventory.apply(frame)) is not None:
                        yield environments
            except grpc.aio.AioRpcError as error:
                if error.code() != grpc.StatusCode.UNAVAILABLE:
                    raise_status(error)
                reconnect = True
            finally:
                stream.cancel()
            if not reconnect:
                raise RuntimeError("EnvironmentService inventory stream ended")
            await asyncio.sleep(RECONNECT_PAUSE_SECONDS)

    @staticmethod
    def _uid(target: EnvironmentRef) -> str:
        if not target.uid:
            raise ValueError("Environment UID is required")
        return target.uid

    @classmethod
    def _copy_target(cls, target: EnvironmentRef) -> identity_pb2.EnvironmentTarget:
        cls._require_target(target)
        return identity_pb2.EnvironmentTarget(name=target.name, uid=target.uid)

    @staticmethod
    def _require_target(target: EnvironmentRef) -> None:
        if not target.name or not target.uid:
            raise ValueError("an Environment name and UID are required")
