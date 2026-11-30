"""PolicyService as the App calls it, over a port-forward with the App's fixture service certificate.

Scenarios create, read and delete Identities through the shared `PolicyClient` instead of writing `Identity` custom
resources, so they hold for either `identity_store`.
"""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from agentplane.grpc.calls import dial
from agentplane.policy_controller.testing.policy_client import PolicyClient
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import forward
from agentplane.system_tests.driver.tls import service_svid_credentials

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//grpcio

POLICY_CONTROLLER = "policy-controller"
# The Policy Controller's `grpc-tls` Service port.
POLICY_CONTROLLER_PORT = 8083
REQUEST_TIMEOUT_SECONDS = 30.0


@asynccontextmanager
async def policy_client(cluster: Cluster) -> AsyncIterator[PolicyClient]:
    """A PolicyService client authenticated as the App, a reader and writer; open for the context's life."""
    credentials = await service_svid_credentials(cluster, "app-workload-tls")
    async with (
        forward(cluster, f"service/{POLICY_CONTROLLER}", remote_port=POLICY_CONTROLLER_PORT) as target,
        dial(
            target,
            channel_credentials=credentials,
            server_name=f"{POLICY_CONTROLLER}.{cluster.namespace}.svc.cluster.local",
        ) as channel,
    ):
        yield PolicyClient(channel, timeout_s=REQUEST_TIMEOUT_SECONDS)
