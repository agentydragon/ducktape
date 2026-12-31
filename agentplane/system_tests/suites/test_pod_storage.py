"""Workspace replacement and Session deletion on an isolated native Pod stack."""

from contextlib import nullcontext
from uuid import uuid4

import pytest
import pytest_asyncio
import pytest_bazel
from google.protobuf import json_format

from agentplane.action_service.api import action_service_pb2
from agentplane.system_tests.deployment.stack import Stack
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.case_batch import Case, CaseBatch, selected_items
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER, POD
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.native_environment import native_environment_scope
from agentplane.system_tests.driver.native_platform import native_environment_clients
from agentplane.system_tests.driver.policy_objects import PolicyObjects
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
# gazelle:include_dep @pypi//protobuf
pytest_plugins = (
    "agentplane.system_tests.deployment.pytest_plugin",
    "agentplane.system_tests.deployment.scripted_pytest_plugin",
)


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def storage_cases(request: pytest.FixtureRequest, cluster: Cluster) -> CaseBatch:
    stack = await prepare_storage(cluster)

    async def fresh(storage: StorageStack) -> None:
        await fresh_workspace_storage_survives_replacement(storage, Executor(backend=POD, cwd="/state/workspaces/work"))

    async def retained(storage: StorageStack) -> None:
        await retained_volumes_survive_environment_deletion(storage)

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


async def test_approved_service_actions_configure_environment_and_list_pools(cluster: Cluster) -> None:
    profile = "fixture-service"
    async with (
        native_environment_clients(cluster) as clients,
        native_environment_scope(cluster, clients) as create,
        PolicyObjects(cluster=cluster) as policies,
    ):
        view = await create(f"systest-settings-{uuid4().hex[:8]}")
        identity = await environment_identity(cluster, view)
        actions = {
            "SetEnvironmentWakeOnSend": {"environment_uid": view.uid, "wake_on_send": True},
            "SetEnvironmentIdleSuspend": {"environment_uid": view.uid, "idle_suspend_after": "1800s"},
            "ListStoragePools": {},
        }
        set_name, binding = await policies.bind(
            view,
            "settings-actions",
            [
                {
                    "exactActions": {},
                    "actions": {"environments": {"names": list(actions)}},
                    "executionProfileId": profile,
                }
            ],
        )

        async def cli(*args: str) -> str:
            return await cluster.exec(
                view.kubernetes_diagnostics.pod.name, CLI, "--json", *args, container=ENVIRONMENT_RUNTIME_CONTAINER
            )

        async def read_policy() -> action_service_pb2.CallerActionPolicy:
            return json_format.Parse(
                await cli("rpc", "actions", "GetActionPolicy", "{}"), action_service_pb2.GetActionPolicyResponse()
            ).action_policy

        await policies.wait_for_effective_policy(
            read_policy, identity_name=identity.name, binding_sets={binding: {set_name}}
        )
        for action, arguments in actions.items():
            printed = await cli(
                *submission("environments", action, arguments, profile=profile, title=action, wait=True)
            )
            receipt = json_format.Parse(printed, action_service_pb2.ActionRequest())
            assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, (action, printed)
            assert "rpc_error" not in receipt.execution.result.struct_value.fields, (action, printed)

        current = await clients.environment.get_environment(view)
        assert current.configuration.wake_on_send
        assert current.configuration.idle_suspend_after.seconds == 1800


# Last: it stops History for a while, and its closed Sessions keep a HarnessStore for the stack's life.
@pytest.mark.timeout(600)
@pytest.mark.scripted_model
async def test_session_command_cannot_cross_deletion(
    deployment: Stack, cluster: Cluster, scripted: ScriptedUpstream
) -> None:
    await deployed_session_command_cannot_cross_deletion((str(deployment.k3s.binary), "crictl"), cluster, scripted)


if __name__ == "__main__":
    pytest_bazel.main()
