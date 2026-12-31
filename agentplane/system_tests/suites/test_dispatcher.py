"""Dispatcher scenarios sharing one k3s stack per Bazel shard."""

from __future__ import annotations

from uuid import uuid4

import pytest
import pytest_bazel
from google.protobuf import json_format

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.proto import session_pb2
from agentplane.system_tests.deployment.stack import Stack
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import native_client
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.native_environment import native_environment_scope
from agentplane.system_tests.driver.native_platform import native_environment_clients
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.session_spec import environment_session_spec
from agentplane.system_tests.scenarios import dispatcher

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep @pypi//protobuf
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)


@pytest.fixture
def crictl_command(deployment: Stack) -> tuple[str, ...]:
    return (str(deployment.k3s.binary), "crictl")


@pytest.mark.timeout(600)
async def test_deployed_dispatcher_wakes_only_opted_in_environment_for_app_and_github_observer_sends(
    crictl_command: tuple[str, ...], cluster: Cluster
) -> None:
    await dispatcher.deployed_dispatcher_wakes_only_opted_in_environment_for_app_and_github_observer_sends(
        crictl_command, cluster
    )


@pytest.mark.timeout(600)
async def test_controller_succession_preserves_runtime(cluster: Cluster) -> None:
    await dispatcher.controller_succession(cluster)


async def test_approved_service_actions_close_and_reopen_session(cluster: Cluster) -> None:
    profile = "fixture-service"
    actions = ("CloseSession", "ReopenSession")
    async with (
        native_environment_clients(cluster) as clients,
        native_environment_scope(cluster, clients) as create,
        native_client(cluster) as dispatcher,
        PolicyObjects(cluster=cluster) as policies,
    ):
        view = await create(f"systest-session-admission-{uuid4().hex[:8]}")
        identity = await environment_identity(cluster, view)
        session_id = str(uuid4())
        await dispatcher.unary(
            dispatcher.stub.CreateSession,
            session_dispatcher_pb2.CreateSessionRequest(
                session_id=session_id,
                identity_uid=identity.uid,
                spec=environment_session_spec(
                    view.uid, harness=session_pb2.HARNESS_CODEX, model="test-model", cwd="/state/workspaces/work"
                ),
            ),
        )
        try:
            arguments = {"session_id": session_id}
            set_name, binding = await policies.bind(
                view,
                "session-admission",
                [
                    {
                        "exactActions": {},
                        "actions": {"sessions": {"names": list(actions)}},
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
            for action, want in zip(
                actions,
                (
                    session_dispatcher_pb2.SessionStatus.ADMISSION_CLOSED,
                    session_dispatcher_pb2.SessionStatus.ADMISSION_OPEN,
                ),
                strict=True,
            ):
                printed = await cli(
                    *submission("sessions", action, arguments, profile=profile, title=action, wait=True)
                )
                receipt = json_format.Parse(printed, action_service_pb2.ActionRequest())
                assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, printed
                assert "rpc_error" not in receipt.execution.result.struct_value.fields, printed
                assert (await dispatcher.get_session(session_id)).status.admission == want
        finally:
            await dispatcher.unary(
                dispatcher.stub.CloseSession, session_dispatcher_pb2.CloseSessionRequest(session_id=session_id)
            )


if __name__ == "__main__":
    pytest_bazel.main()
