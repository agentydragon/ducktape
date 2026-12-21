"""Native clients and exact control routing for system-test platform scenarios."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass

import grpc

from agentplane.grpc.calls import ServiceError
from agentplane.history_service.client import HistoryServiceClient
from agentplane.proto import identity_pb2
from agentplane.session_dispatcher.client import SandboxControlClient, SandboxRunner
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import forward
from agentplane.system_tests.driver.environment_transport import (
    ENVIRONMENT_PORT,
    ENVIRONMENT_SERVICE,
    EnvironmentServiceClient,
)
from agentplane.system_tests.driver.native_auth import (
    CROSSPLANE_PROVIDER_TEST_SVID_SECRET,
    NATIVE_CLIENT_SVID_SECRET,
    RUNTIME_PROXY_TEST_READER_SECRET,
)
from agentplane.system_tests.driver.tls import service_svid_credentials

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

DISPATCHER_SERVICE = "sessions"
HISTORY_SERVICE = "history-service"
SERVICE_PORT = 8080
REQUEST_TIMEOUT_SECONDS = 30.0
RUNNER_READY_SECONDS = 120.0


@dataclass(frozen=True)
class NativeSandboxClients:
    """Environment and Runner-control clients for native Sandbox ownership."""

    cluster: Cluster
    environment: EnvironmentServiceClient
    control: SandboxControlClient
    host_control: SandboxControlClient

    def runner(self, target: identity_pb2.EnvironmentTarget) -> SandboxRunner:
        """Address this exact Sandbox through the Environments Service."""
        if not target.name or not target.uid:
            raise ValueError("runner status requires an Environment name and UID")
        namespace = self.cluster.namespace
        destination = identity_pb2.SandboxDestination(
            owner=identity_pb2.ServiceAccount(namespace=namespace, name=target.name),
            target=identity_pb2.EnvironmentTarget(namespace=namespace, name=target.name, uid=target.uid),
        )
        return SandboxRunner(self.control, destination, host_control=self.host_control)

    async def ready_runner(self, target: identity_pb2.EnvironmentTarget) -> SandboxRunner:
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
class NativePlatformClients(NativeSandboxClients):
    """Native Sandbox, Dispatcher, and History clients."""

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
async def native_dispatcher_client(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[SessionDispatcherClient]:
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    async with (
        forward(cluster, f"service/{DISPATCHER_SERVICE}", remote_port=SERVICE_PORT) as target,
        SessionDispatcherClient.connect(
            target,
            request_timeout_s=REQUEST_TIMEOUT_SECONDS,
            channel_credentials=credentials,
            server_name=f"{DISPATCHER_SERVICE}.{cluster.namespace}.svc.cluster.local",
        ) as dispatcher,
    ):
        yield dispatcher


async def _service_target(cluster: Cluster, service: str, port: int) -> str:
    """Use the stable Service IP through the replica crashes and rollouts under test."""
    cluster_ip = await cluster.kubectl("get", "service", service, "-o", "jsonpath={.spec.clusterIP}")
    return f"{cluster_ip}:{port}"


async def _environment_peer(cluster: Cluster) -> tuple[str, str]:
    # Standalone fixtures serve their own endpoint. The embedded Control Plane
    # serves management and the Runtime proxy on the Dispatcher listener.
    legacy = await cluster.kubectl("get", "service", ENVIRONMENT_SERVICE, "--ignore-not-found", "-o", "name")
    service, port = (ENVIRONMENT_SERVICE, ENVIRONMENT_PORT) if legacy else ("sessions", 8080)
    return await _service_target(cluster, service, port), f"{service}.{cluster.namespace}.svc.cluster.local"


@asynccontextmanager
async def native_environment_client(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[EnvironmentServiceClient]:
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    target, server_name = await _environment_peer(cluster)
    async with EnvironmentServiceClient.connect(
        target, channel_credentials=credentials, server_name=server_name
    ) as environment:
        yield environment


@asynccontextmanager
async def template_writer_client(cluster: Cluster) -> AsyncIterator[EnvironmentServiceClient]:
    """EnvironmentService as the fixture's template writer, which writes the templates Sandboxes name."""
    credentials = await service_svid_credentials(cluster, CROSSPLANE_PROVIDER_TEST_SVID_SECRET)
    async with native_environment_client(cluster, credentials) as environment:
        yield environment


@asynccontextmanager
async def native_sandbox_clients(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[NativeSandboxClients]:
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    target, server_name = await _environment_peer(cluster)
    async with EnvironmentServiceClient.connect(
        target, channel_credentials=credentials, server_name=server_name
    ) as environment:
        yield NativeSandboxClients(
            cluster=cluster,
            environment=environment,
            control=SandboxControlClient(
                control_target=target,
                request_timeout_s=REQUEST_TIMEOUT_SECONDS,
                channel_credentials=await service_svid_credentials(cluster, RUNTIME_PROXY_TEST_READER_SECRET),
                server_name=server_name,
            ),
            host_control=SandboxControlClient(
                control_target=await _service_target(cluster, "runtime-gateway", 8082),
                request_timeout_s=REQUEST_TIMEOUT_SECONDS,
                channel_credentials=await service_svid_credentials(cluster, "sessions-client-workload-tls"),
                server_name=f"runtime-gateway.{cluster.namespace}.svc.cluster.local",
            ),
        )


@asynccontextmanager
async def native_platform_clients(cluster: Cluster) -> AsyncIterator[NativePlatformClients]:
    credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    async with (
        native_sandbox_clients(cluster, credentials) as sandbox,
        native_dispatcher_client(cluster, credentials) as dispatcher,
        native_history_client(cluster, credentials) as history,
    ):
        yield NativePlatformClients(
            cluster=cluster,
            environment=sandbox.environment,
            control=sandbox.control,
            host_control=sandbox.host_control,
            dispatcher=dispatcher,
            history=history,
        )


@asynccontextmanager
async def sandbox_harness_host(cluster: Cluster) -> AsyncIterator[SandboxControlClient]:
    """Open the session reader's authenticated HarnessHost route for exact Sandbox status."""
    credentials = await service_svid_credentials(cluster, "sessions-client-workload-tls")
    async with forward(cluster, "service/runtime-gateway", remote_port=ENVIRONMENT_PORT) as target:
        yield SandboxControlClient(
            control_target=target,
            request_timeout_s=REQUEST_TIMEOUT_SECONDS,
            channel_credentials=credentials,
            server_name=f"runtime-gateway.{cluster.namespace}.svc.cluster.local",
        )
