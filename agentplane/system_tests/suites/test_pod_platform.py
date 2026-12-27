"""Pod workload trust and Egress credentials with native fixture identities.

The trust and route checks need no Session. The Egress credential cases use
Environment-created Sandbox descriptors and exercise the real controller and proxy.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import suppress
from uuid import uuid4

import pytest
import pytest_asyncio
import pytest_bazel

from agentplane.system_tests.driver.action_cli import CLI
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import POD_TEMPLATE, Environments
from agentplane.system_tests.driver.native_environment import native_environment_scope
from agentplane.system_tests.driver.native_platform import NativeEnvironmentClients, native_environment_clients
from agentplane.system_tests.driver.native_pod_pool import Borrow, shared_pod
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.scenarios import cert_manager_reissue, egress_native, workload_trust
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)
pytestmark = pytest.mark.asyncio(loop_scope="module")


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def sandbox_clients(cluster: Cluster) -> AsyncIterator[NativeEnvironmentClients]:
    async with native_environment_clients(cluster) as clients:
        yield clients


@pytest_asyncio.fixture(loop_scope="module")
async def native_sandbox(cluster: Cluster, sandbox_clients: NativeEnvironmentClients) -> AsyncIterator[Environments]:
    async with native_environment_scope(cluster, sandbox_clients) as create:
        yield create


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def native_trust_pod(cluster: Cluster, sandbox_clients: NativeEnvironmentClients) -> AsyncIterator[Borrow]:
    async with shared_pod(cluster, sandbox_clients) as borrow:
        yield borrow


async def test_a_cluster_ca_leaf_with_a_live_sandbox_uri_is_refused(cluster: Cluster, native_trust_pod: Borrow) -> None:
    async with native_trust_pod() as view:
        await workload_trust.a_cluster_ca_leaf_with_a_live_sandbox_uri_is_refused(cluster, view)


async def test_a_cluster_ca_leaf_naming_the_proxy_is_refused_by_the_runner(
    cluster: Cluster, native_trust_pod: Borrow
) -> None:
    async with native_trust_pod() as view:
        await workload_trust.a_cluster_ca_leaf_naming_the_proxy_is_refused_by_the_runner(
            cluster, view, route=workload_trust.RunnerControlRoute.PORT_FORWARD
        )


async def test_a_cluster_ca_leaf_at_a_runner_address_is_refused_by_runtime_proxy(
    cluster: Cluster, native_trust_pod: Borrow
) -> None:
    async with native_trust_pod() as view:
        await workload_trust.a_cluster_ca_leaf_at_a_runner_address_is_refused_by_runtime_proxy(cluster, view)


async def test_pod_cli_reaches_sessions_and_environments(cluster: Cluster, native_trust_pod: Borrow) -> None:
    async with native_trust_pod() as view:
        pod = view.kubernetes_diagnostics.pod.name
        args = ("exec", pod, "-c", "environment-runtime", "--", CLI)
        await cluster.kubectl(*args, "session-dispatcher", "list", "--limit", "1")
        await cluster.kubectl(*args, "environments", "list", "--limit", "1")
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


async def test_a_command_box_presents_its_own_svid(cluster: Cluster, native_sandbox: Environments) -> None:
    view = await native_sandbox(f"systest-egress-box-{uuid4().hex[:8]}", template=POD_TEMPLATE)
    async with PolicyObjects(cluster=cluster) as policy_objects:
        await egress_native.a_command_box_presents_its_own_svid(cluster, view, policy_objects)


if __name__ == "__main__":
    pytest_bazel.main()
