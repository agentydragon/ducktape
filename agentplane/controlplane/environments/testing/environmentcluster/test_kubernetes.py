"""The Environment fixture takes its execution Identity, and that Identity's UID, from PolicyService."""

from collections.abc import AsyncIterator

import pytest
import pytest_bazel

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import environment_cluster
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer, kubernetes_apiserver


@pytest.fixture
async def api_server() -> AsyncIterator[KubernetesApiServer]:
    async with kubernetes_apiserver() as server:
        yield server


async def test_execution_identity_is_served(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> None:
    async with environment_cluster(api_server, policy_controllers) as environment:
        served = await (await policy_controllers.serving(environment.namespace)).get_identity(
            environment.execution_identity_name
        )
        assert served is not None
        assert served.identity.uid == environment.execution_identity_uid != ""


if __name__ == "__main__":
    pytest_bazel.main()
