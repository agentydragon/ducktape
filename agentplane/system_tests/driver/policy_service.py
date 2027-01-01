"""PolicyService over the cluster Service authenticated with a fixture service certificate."""

import asyncio
from collections.abc import AsyncIterator
from contextlib import AbstractAsyncContextManager, asynccontextmanager

from agentplane.grpc.calls import dial
from agentplane.policy.testing.policy_client import PolicyClient
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_auth import CROSSPLANE_PROVIDER_TEST_SVID_SECRET
from agentplane.system_tests.driver.tls import service_svid_credentials

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//grpcio

POLICY_CONTROLLER = "policy-controller"
# The Policy Controller's `grpc-tls` Service port.
POLICY_CONTROLLER_PORT = 8083
REQUEST_TIMEOUT_SECONDS = 30.0


def policy_client(cluster: Cluster) -> AbstractAsyncContextManager[PolicyClient]:
    """PolicyService as the App, for Identity operations and ordinary policy reads."""
    return _policy_client(cluster, "app-workload-tls")


def policy_manager_client(cluster: Cluster) -> AbstractAsyncContextManager[PolicyClient]:
    """PolicyService authenticated as the system fixture's policy manager."""
    return _policy_client(cluster, CROSSPLANE_PROVIDER_TEST_SVID_SECRET)


def actions_policy_client(cluster: Cluster) -> AbstractAsyncContextManager[PolicyClient]:
    """PolicyService authenticated as the Action Service, for Action-box registration writes."""
    return _policy_client(cluster, "actions-workload-tls")


@asynccontextmanager
async def _policy_client(cluster: Cluster, secret_name: str) -> AsyncIterator[PolicyClient]:
    credentials = await service_svid_credentials(cluster, secret_name)
    target = await cluster.service_target(POLICY_CONTROLLER, POLICY_CONTROLLER_PORT)
    async with dial(
        target,
        channel_credentials=credentials,
        server_name=f"{POLICY_CONTROLLER}.{cluster.namespace}.svc.cluster.local",
    ) as channel:
        # Deployment availability can precede Service routing in K3s. Establish
        # the connection before the first policy write, which we cannot replay.
        await asyncio.wait_for(channel.channel_ready(), timeout=REQUEST_TIMEOUT_SECONDS)
        yield PolicyClient(channel, timeout_s=REQUEST_TIMEOUT_SECONDS)
