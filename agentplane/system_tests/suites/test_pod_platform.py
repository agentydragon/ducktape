"""Pod workload trust and Egress credentials with native fixture identities.

The trust and route checks need no Session. The Egress credential cases use
Environment descriptors and exercise the real controller and proxy.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import suppress
from uuid import uuid4

import pytest
import pytest_asyncio
import pytest_bazel
from google.protobuf import json_format

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import native_client
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER, Environments
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.native_environment import native_environment_scope
from agentplane.system_tests.driver.native_platform import NativeEnvironmentClients, native_environment_clients
from agentplane.system_tests.driver.native_pod_pool import Borrow, shared_pod
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.session_spec import environment_session_spec
from agentplane.system_tests.scenarios import cert_manager_reissue, egress_native, workload_trust
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep @pypi//protobuf
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)
pytestmark = pytest.mark.asyncio(loop_scope="module")


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def environment_clients(cluster: Cluster) -> AsyncIterator[NativeEnvironmentClients]:
    async with native_environment_clients(cluster) as clients:
        yield clients


@pytest_asyncio.fixture(loop_scope="module")
async def native_environment(
    cluster: Cluster, environment_clients: NativeEnvironmentClients
) -> AsyncIterator[Environments]:
    async with native_environment_scope(cluster, environment_clients) as create:
        yield create


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def native_trust_pod(cluster: Cluster, environment_clients: NativeEnvironmentClients) -> AsyncIterator[Borrow]:
    async with shared_pod(cluster, environment_clients) as borrow:
        yield borrow


async def test_a_cluster_ca_leaf_with_a_live_environment_uri_is_refused(
    cluster: Cluster, native_trust_pod: Borrow
) -> None:
    async with native_trust_pod() as view:
        await workload_trust.a_cluster_ca_leaf_with_a_live_environment_uri_is_refused(cluster, view)


async def test_a_cluster_ca_leaf_naming_the_proxy_is_refused_by_the_runner(
    cluster: Cluster, native_trust_pod: Borrow
) -> None:
    async with native_trust_pod() as view:
        await workload_trust.a_cluster_ca_leaf_naming_the_proxy_is_refused_by_the_runner(cluster, view)


async def test_a_cluster_ca_leaf_at_a_runner_address_is_refused_by_runtime_proxy(
    cluster: Cluster, native_trust_pod: Borrow
) -> None:
    async with native_trust_pod() as view:
        await workload_trust.a_cluster_ca_leaf_at_a_runner_address_is_refused_by_runtime_proxy(cluster, view)


async def test_pod_cli_reaches_sessions_and_environments(cluster: Cluster, native_trust_pod: Borrow) -> None:
    async with native_trust_pod() as view:
        pod = view.kubernetes_diagnostics.pod.name
        args = ("exec", pod, "-c", "environment-runtime", "--", CLI)
        await cluster.kubectl(*args, "rpc", "sessions", "ListSessions", '{"limit":1}')
        await cluster.kubectl(*args, "rpc", "environments", "ListEnvironments", '{"limit":1}')
        try:
            guide = await cluster.kubectl(*args, "guide", "/actions/index.md")
            assert "# Agentplane Actions" in guide
            guide = await cluster.kubectl(*args, "guide", "/egress/credentials.md")
            assert "# Use credentials through the proxy" in guide
            guide = await cluster.kubectl(*args, "guide", "/notifications/index.md")
            assert "# Agentplane notifications" in guide
        except Exception:
            for name, target, container in (
                ("sidecar", pod, "egress-sidecar"),
                ("proxy", "deployment/egress", "proxy"),
                ("docs", "deployment/docs", "docs"),
            ):
                with suppress(Exception):
                    logs = await cluster.kubectl("logs", target, "-c", container)
                    (undeclared_outputs_dir() / f"guide-{name}.log").write_text(logs, encoding="utf-8")
            raise


async def test_cert_manager_reissues_a_deleted_tls_secret(cluster: Cluster) -> None:
    await cert_manager_reissue.cert_manager_reissues_a_deleted_tls_secret(cluster)


async def test_a_command_box_presents_its_own_svid(cluster: Cluster, native_environment: Environments) -> None:
    view = await native_environment(f"systest-egress-box-{uuid4().hex[:8]}")
    async with PolicyObjects(cluster=cluster) as policy_objects:
        await egress_native.a_command_box_presents_its_own_svid(cluster, view, policy_objects)


async def test_approved_service_actions_close_and_reopen_session(cluster: Cluster, native_trust_pod: Borrow) -> None:
    profile = "fixture-service"
    actions = ("CloseSession", "ReopenSession")
    async with (
        native_trust_pod() as view,
        native_client(cluster) as dispatcher,
        PolicyObjects(cluster=cluster) as policies,
    ):
        identity = await environment_identity(cluster, view)
        session_id = str(uuid4())
        await dispatcher.unary(
            dispatcher.stub.CreateSession,
            session_dispatcher_pb2.CreateSessionRequest(
                session_id=session_id,
                identity=identity,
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
                assert (await dispatcher.get_session(session_id)).status.admission == want
        finally:
            await dispatcher.unary(
                dispatcher.stub.CloseSession, session_dispatcher_pb2.CloseSessionRequest(session_id=session_id)
            )


if __name__ == "__main__":
    pytest_bazel.main()
