"""A real Environment record for tests that own their Kubernetes control plane."""

from collections.abc import AsyncIterator

import pytest

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import (
    EnvironmentCluster,
    environment_cluster,
)
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer


@pytest.fixture
async def environment(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[EnvironmentCluster]:
    async with environment_cluster(api_server, policy_controllers) as started:
        yield started
