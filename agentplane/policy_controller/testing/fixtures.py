"""The test's Policy Controllers, one per policy namespace of its API server.

Register per module (`pytest_plugins`) next to the fixtures that start launchers taking a `PolicyController`.
"""

from collections.abc import AsyncIterator
from contextlib import AsyncExitStack
from pathlib import Path

import pytest

from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer


@pytest.fixture
async def policy_controllers(api_server: KubernetesApiServer, tmp_path: Path) -> AsyncIterator[PolicyControllers]:
    async with AsyncExitStack() as stack:
        yield PolicyControllers(api_server.kubeconfig, tmp_path, stack)
