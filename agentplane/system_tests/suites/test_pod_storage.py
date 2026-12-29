"""Workspace replacement and Session deletion on an isolated native Pod stack."""

from contextlib import nullcontext

import pytest
import pytest_asyncio
import pytest_bazel

from agentplane.system_tests.deployment.stack import Stack
from agentplane.system_tests.driver.case_batch import Case, CaseBatch, selected_items
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import POD_TEMPLATE
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session_deletion import deployed_session_command_cannot_cross_deletion
from agentplane.system_tests.scenarios.storage import (
    StorageStack,
    fresh_workspace_storage_survives_replacement,
    prepare_storage,
    retained_volumes_survive_environment_deletion,
)

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep //agentplane/system_tests/deployment:scripted_pytest_plugin
pytest_plugins = (
    "agentplane.system_tests.deployment.pytest_plugin",
    "agentplane.system_tests.deployment.scripted_pytest_plugin",
)


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def storage_cases(request: pytest.FixtureRequest, cluster: Cluster) -> CaseBatch:
    stack = await prepare_storage(cluster)

    async def fresh(storage: StorageStack) -> None:
        await fresh_workspace_storage_survives_replacement(
            storage, Executor(template=POD_TEMPLATE, cwd="/state/workspaces/work")
        )

    async def retained(storage: StorageStack) -> None:
        await retained_volumes_survive_environment_deletion(storage, POD_TEMPLATE)

    scenarios = {
        test_fresh_workspace_storage_survives_replacement: fresh,
        test_retained_volumes_survive_environment_deletion: retained,
    }
    cases = {
        item.nodeid: Case.for_item(item, scenarios[item.obj])
        for item in selected_items(request)
        if item.obj in scenarios
    }
    async with CaseBatch.running(cases, limit=2, worker_scope=lambda: nullcontext(stack)) as batch:
        # Both cases need History. Finish their cleanup before pytest can start the outage.
        for name in cases:
            await batch.result(name)
        return batch


@pytest.mark.case_batch
@pytest.mark.asyncio(loop_scope="module")
async def test_fresh_workspace_storage_survives_replacement(
    storage_cases: CaseBatch, request: pytest.FixtureRequest
) -> None:
    await storage_cases.report(request)


@pytest.mark.case_batch
@pytest.mark.asyncio(loop_scope="module")
async def test_retained_volumes_survive_environment_deletion(
    storage_cases: CaseBatch, request: pytest.FixtureRequest
) -> None:
    await storage_cases.report(request)


# Last: it stops History for a while, and its closed Sessions keep a HarnessStore for the stack's life.
@pytest.mark.timeout(600)
@pytest.mark.scripted_model
async def test_session_command_cannot_cross_deletion(
    deployment: Stack, cluster: Cluster, scripted: ScriptedUpstream
) -> None:
    await deployed_session_command_cannot_cross_deletion((str(deployment.k3s.binary), "crictl"), cluster, scripted)


if __name__ == "__main__":
    pytest_bazel.main()
