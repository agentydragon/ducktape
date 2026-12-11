"""PolicyService over a port-forward authenticated with a fixture service certificate."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from agentplane.grpc.calls import dial
from agentplane.policy_controller.testing.policy_client import PolicyClient
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import forward
from agentplane.system_tests.driver.native_auth import CROSSPLANE_PROVIDER_TEST_SVID_SECRET
from agentplane.system_tests.driver.tls import service_svid_credentials

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//grpcio

POLICY_CONTROLLER = "policy-controller"
# The Policy Controller's `grpc-tls` Service port.
POLICY_CONTROLLER_PORT = 8083
REQUEST_TIMEOUT_SECONDS = 30.0


@asynccontextmanager
async def policy_client(cluster: Cluster) -> AsyncIterator[PolicyClient]:
    """PolicyService as the App, for Identity operations and ordinary policy reads."""
    async with _policy_client(cluster, "app-workload-tls") as client:
        yield client


@asynccontextmanager
async def policy_manager_client(cluster: Cluster) -> AsyncIterator[PolicyClient]:
    """PolicyService authenticated as the system fixture's policy manager."""
    async with _policy_client(cluster, CROSSPLANE_PROVIDER_TEST_SVID_SECRET) as client:
        yield client


@asynccontextmanager
async def actions_policy_client(cluster: Cluster) -> AsyncIterator[PolicyClient]:
    """PolicyService authenticated as the Action Service, for Action-box registration writes."""
    async with _policy_client(cluster, "actions-workload-tls") as client:
        yield client


@asynccontextmanager
async def _policy_client(cluster: Cluster, secret_name: str) -> AsyncIterator[PolicyClient]:
    credentials = await service_svid_credentials(cluster, secret_name)
    async with (
        forward(cluster, f"service/{POLICY_CONTROLLER}", remote_port=POLICY_CONTROLLER_PORT) as target,
        dial(
            target,
            channel_credentials=credentials,
            server_name=f"{POLICY_CONTROLLER}.{cluster.namespace}.svc.cluster.local",
        ) as channel,
    ):
        yield PolicyClient(channel, timeout_s=REQUEST_TIMEOUT_SECONDS)
