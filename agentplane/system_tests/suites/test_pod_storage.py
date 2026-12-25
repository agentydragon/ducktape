"""Workspace replacement and Session deletion on an isolated native Pod stack."""

import pytest
import pytest_bazel

from agentplane.system_tests.deployment.stack import Stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.sandbox import POD_TEMPLATE
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session_deletion import deployed_session_command_cannot_cross_deletion
from agentplane.system_tests.scenarios.storage import (
    fresh_workspace_storage_survives_replacement,
    retained_volumes_survive_environment_deletion,
)

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)


async def test_fresh_workspace_storage_survives_replacement(cluster: Cluster) -> None:
    await fresh_workspace_storage_survives_replacement(
        cluster, Executor(template=POD_TEMPLATE, cwd="/state/workspaces/work"), vm_storage=None
    )


async def test_retained_volumes_survive_environment_deletion(cluster: Cluster) -> None:
    await retained_volumes_survive_environment_deletion(cluster, POD_TEMPLATE)


# Last: it stops History for a while, and its closed Sessions keep a HarnessStore for the stack's life.
@pytest.mark.timeout(600)
@pytest.mark.scripted_model
async def test_session_command_cannot_cross_deletion(
    deployment: Stack, cluster: Cluster, scripted: ScriptedUpstream
) -> None:
    await deployed_session_command_cannot_cross_deletion((str(deployment.k3s.binary), "crictl"), cluster, scripted)


if __name__ == "__main__":
    pytest_bazel.main()
