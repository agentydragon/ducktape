"""Executable vm_manual scenarios sharing one k3s stack."""

from __future__ import annotations

import pytest
import pytest_bazel

from agentplane.app.testing.client import Client
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import VM_WORKING_DIRECTORY, Environments
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.native_platform import environment_harness_host
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios import storage, suspend_resume
from agentplane.system_tests.vm import guest_logs
from agentplane.system_tests.vm.block_storage import STORAGE_CLASS
from agentplane.system_tests.vm.configuration import VM

# gazelle:include_dep //agentplane/system_tests/vm:pytest_plugin
# gazelle:include_dep //agentplane/system_tests:app_fixtures
# gazelle:include_dep //agentplane/system_tests/deployment:scripted_pytest_plugin
pytest_plugins = (
    "agentplane.system_tests.vm.pytest_plugin",
    "agentplane.system_tests.app_fixtures",
    "agentplane.system_tests.deployment.scripted_pytest_plugin",
)

pytestmark = pytest.mark.vm_environments


async def test_fresh_workspace_storage_survives_replacement(cluster: Cluster, executor: Executor) -> None:
    stack = await storage.prepare_storage(
        cluster, vm_storage=storage.VmStorage(storage_class=STORAGE_CLASS, check_boot=guest_logs.check_boot)
    )
    await storage.fresh_workspace_storage_survives_replacement(stack, executor)


@pytest.fixture
def executor() -> Executor:
    return Executor(backend=VM, cwd=VM_WORKING_DIRECTORY)


@pytest.mark.scripted_model
async def test_two_harness_sessions_keep_their_context_after_environment_suspend_resume(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    environments: Environments,
    scripted: ScriptedUpstream,
    executor: Executor,
) -> None:
    async with environment_harness_host(cluster) as control:
        await suspend_resume.two_harness_sessions_keep_their_context_after_environment_suspend_resume(
            cluster, client, dispatcher, control, environments, scripted, executor
        )


if __name__ == "__main__":
    pytest_bazel.main()
