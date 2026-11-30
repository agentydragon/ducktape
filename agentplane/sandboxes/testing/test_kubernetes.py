"""The Sandbox fixture takes its execution Identity, and that Identity's UID, from PolicyService."""

from collections.abc import AsyncIterator

import pytest
import pytest_bazel

from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.sandboxes.testing.kubernetes import sandbox_cluster
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer, kubernetes_apiserver


@pytest.fixture
async def api_server() -> AsyncIterator[KubernetesApiServer]:
    async with kubernetes_apiserver() as server:
        yield server


async def assert_execution_identity_is_served(api_server: KubernetesApiServer, controllers: PolicyControllers) -> None:
    async with sandbox_cluster(api_server, controllers) as sandbox:
        served = await (await controllers.serving(sandbox.namespace)).get_identity(sandbox.execution_identity_name)
        assert served is not None
        assert served.identity.uid == sandbox.execution_identity_uid != ""


async def test_kubernetes_store(api_server: KubernetesApiServer, policy_controllers: PolicyControllers) -> None:
    await assert_execution_identity_is_served(api_server, policy_controllers)


async def test_database_store(api_server: KubernetesApiServer, database_policy_controllers: PolicyControllers) -> None:
    await assert_execution_identity_is_served(api_server, database_policy_controllers)


if __name__ == "__main__":
    pytest_bazel.main()
