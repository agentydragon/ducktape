"""Test transport to the native Session Dispatcher with an existing bound service identity."""

import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass, field

import grpc

from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_auth import NATIVE_CLIENT_SVID_SECRET
from agentplane.system_tests.driver.port_forward import PortForward, async_port_forward
from agentplane.system_tests.driver.tls import service_svid_credentials

SERVICE = "controlplane"


@dataclass(frozen=True)
class Caller:
    channel_credentials: grpc.ChannelCredentials | None = field(default=None, repr=False)


async def service_caller(cluster: Cluster, component: str, *, certificate_secret: str) -> tuple[Caller, str, str]:
    """Use a role certificate on a real TLS channel; Pod details are diagnostic only."""
    pods = json.loads(await cluster.kubectl("get", "pods", "-l", f"app.kubernetes.io/name={component}", "-o", "json"))
    pod = next(item for item in pods["items"] if not item["metadata"].get("deletionTimestamp"))
    credentials = await service_svid_credentials(cluster, certificate_secret)
    return Caller(channel_credentials=credentials), pod["metadata"]["name"], pod["metadata"]["uid"]


@asynccontextmanager
async def forward(
    cluster: Cluster, resource: str = f"service/{SERVICE}", *, remote_port: int = 8080
) -> AsyncIterator[str]:
    """Port-forward the native gRPC endpoint; the caller owns the process lifetime."""
    port_forward = PortForward(
        cluster.command("port-forward"),
        resource=resource,
        local_address="127.0.0.1",
        local_port=None,
        remote_port=remote_port,
        readiness_timeout_s=30,
    )
    async with async_port_forward(port_forward) as target:
        yield target


async def dispatcher_peer(cluster: Cluster) -> tuple[str, str]:
    """Dial the Service IP and verify its DNS identity even when a Dispatcher Pod is replaced."""
    return await cluster.service_target(SERVICE, 8080), f"{SERVICE}.{cluster.namespace}.svc.cluster.local"


@asynccontextmanager
async def native_client(
    cluster: Cluster, credentials: grpc.ChannelCredentials | None = None
) -> AsyncIterator[SessionDispatcherClient]:
    """Own a native channel using the existing backend-authorized test principal."""
    if credentials is None:
        credentials = await service_svid_credentials(cluster, NATIVE_CLIENT_SVID_SECRET)
    target, server_name = await dispatcher_peer(cluster)
    async with SessionDispatcherClient.connect(
        target, request_timeout_s=30, channel_credentials=credentials, server_name=server_name
    ) as client:
        yield client
