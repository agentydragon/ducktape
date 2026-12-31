"""Native clients and exact control routing for system-test platform scenarios."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass

import grpc

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient, EnvironmentRunner
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.grpc.calls import ServiceError
from agentplane.history_service.client import HistoryServiceClient
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import dispatcher_peer, forward, native_client
from agentplane.system_tests.driver.environment import Backend
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.native_auth import NATIVE_CLIENT_SVID_SECRET, RUNTIME_PROXY_TEST_READER_SECRET
from agentplane.system_tests.driver.tls import service_svid_credentials

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

HISTORY_SERVICE = "history-service"
SERVICE_PORT = 8080
REQUEST_TIMEOUT_SECONDS = 30.0
RUNNER_READY_SECONDS = 120.0


@dataclass(frozen=True)
class NativeEnvironmentClients:
    """Environment and Runner-control clients for native Environment ownership."""

    cluster: Cluster
    environment: EnvironmentServiceClient
    control: EnvironmentControlClient
    host_control: EnvironmentControlClient

    def runner(self, target: identity_pb2.EnvironmentTarget) -> EnvironmentRunner:
        """Address this exact Environment through the Environments Service."""
        if not target.name or not target.uid:
            raise ValueError("runner status requires an Environment name and UID")
        destination = identity_pb2.EnvironmentDestination(target=identity_pb2.EnvironmentTarget(uid=target.uid))
        return EnvironmentRunner(self.control, destination, host_control=self.host_control)

    async def ready_runner(self, target: identity_pb2.EnvironmentTarget) -> EnvironmentRunner:
        """Wait for this exact Runner using only retry-safe status reads."""
        async with asyncio.timeout(RUNNER_READY_SECONDS):
            while True:
                runner = self.runner(target)
                try:
                    await runner.status()
                    return runner
                except TimeoutError:
                    pass
                except ServiceError as error:
                    if error.code != grpc.StatusCode.UNAVAILABLE:
                        raise
                await asyncio.sleep(0.25)


@dataclass(frozen=True)
class NativePlatformClients(NativeEnvironmentClients):
    """Native Environment, Dispatcher, and History clients."""

    dispatcher: SessionDispatcherClient
    history: HistoryServiceClient


@asynccontextmanager
async def native_history_client(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[HistoryServiceClient]:
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    async with (
        forward(cluster, f"service/{HISTORY_SERVICE}", remote_port=SERVICE_PORT) as target,
        HistoryServiceClient(
            target,
            request_timeout_s=REQUEST_TIMEOUT_SECONDS,
            channel_credentials=credentials,
            server_name=f"{HISTORY_SERVICE}.{cluster.namespace}.svc.cluster.local",
        ) as history,
    ):
        yield history


@asynccontextmanager
async def native_environment_client(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[EnvironmentServiceClient]:
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    target, server_name = await dispatcher_peer(cluster)
    async with EnvironmentServiceClient.connect(
        target, channel_credentials=credentials, server_name=server_name
    ) as environment:
        yield environment


async def create_spec(
    cluster: Cluster, backend: Backend, *, identity_uid: str
) -> environment_service_pb2.EnvironmentSpec:
    """`EnvironmentServiceClient.create_spec`, for a caller without that client."""
    async with native_environment_client(cluster) as environment:
        return await environment.create_spec(backend, identity_uid=identity_uid)


@asynccontextmanager
async def native_environment_clients(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[NativeEnvironmentClients]:
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    target, server_name = await dispatcher_peer(cluster)
    async with EnvironmentServiceClient.connect(
        target, channel_credentials=credentials, server_name=server_name
    ) as environment:
        yield NativeEnvironmentClients(
            cluster=cluster,
            environment=environment,
            control=EnvironmentControlClient(
                control_target=target,
                request_timeout_s=REQUEST_TIMEOUT_SECONDS,
                channel_credentials=await service_svid_credentials(cluster, RUNTIME_PROXY_TEST_READER_SECRET),
                server_name=server_name,
            ),
            host_control=EnvironmentControlClient(
                control_target=await cluster.service_target("runtime-gateway", 8082),
                request_timeout_s=REQUEST_TIMEOUT_SECONDS,
                channel_credentials=await service_svid_credentials(cluster, "controlplane-client-workload-tls"),
                server_name=f"runtime-gateway.{cluster.namespace}.svc.cluster.local",
            ),
        )


@asynccontextmanager
async def native_platform_clients(cluster: Cluster) -> AsyncIterator[NativePlatformClients]:
    credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    async with (
        native_environment_clients(cluster, credentials) as clients,
        native_client(cluster, credentials) as dispatcher,
        native_history_client(cluster, credentials) as history,
    ):
        yield NativePlatformClients(
            cluster=cluster,
            environment=clients.environment,
            control=clients.control,
            host_control=clients.host_control,
            dispatcher=dispatcher,
            history=history,
        )


@asynccontextmanager
async def environment_harness_host(cluster: Cluster) -> AsyncIterator[EnvironmentControlClient]:
    """Open the session reader's authenticated HarnessHost route for exact Environment status."""
    credentials = await service_svid_credentials(cluster, "controlplane-client-workload-tls")
    async with forward(cluster, "service/runtime-gateway", remote_port=8082) as target:
        yield EnvironmentControlClient(
            control_target=target,
            request_timeout_s=REQUEST_TIMEOUT_SECONDS,
            channel_credentials=credentials,
            server_name=f"runtime-gateway.{cluster.namespace}.svc.cluster.local",
        )
