"""Pod workload trust and Egress credentials with native fixture identities.

The trust and route checks need no Session. The Egress credential cases use
Environment descriptors and exercise the real controller and proxy.
"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator
from contextlib import suppress

import pytest
import pytest_asyncio
import pytest_bazel

from agentplane.system_tests.driver.action_cli import CLI
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_platform import NativeEnvironmentClients, native_environment_clients
from agentplane.system_tests.driver.native_pod_pool import Borrow, shared_pod
from agentplane.system_tests.scenarios import cert_manager_reissue, workload_trust
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)
pytestmark = pytest.mark.asyncio(loop_scope="module")


@pytest_asyncio.fixture(scope="module", loop_scope="module")
async def environment_clients(cluster: Cluster) -> AsyncIterator[NativeEnvironmentClients]:
    async with native_environment_clients(cluster) as clients:
        yield clients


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
        args = ("exec", pod, "-c", "environment-runtime", "--")
        await cluster.kubectl(*args, CLI, "rpc", "sessions", "ListSessions", '{"limit":1}')
        await cluster.kubectl(*args, CLI, "rpc", "environments", "ListEnvironments", '{"limit":1}')
        try:
            guide = await cluster.kubectl(*args, CLI, "guide", "/actions/index.md")
            assert "# Agentplane Actions" in guide
            guide = await cluster.kubectl(*args, CLI, "guide", "/egress/credentials.md")
            assert "# Use credentials through the proxy" in guide
            guide = await cluster.kubectl(*args, CLI, "guide", "/notifications/index.md")
            assert "# Agentplane notifications" in guide
            # The installed CLI still reads legacy HTTP. Use its generic RPC
            # command to exercise the new route before moving the guide command.
            port = await cluster.kubectl(
                "get", "service", "docs", "-o", "jsonpath={.spec.ports[?(@.name=='grpc')].port}"
            )
            rpc = json.dumps(
                {
                    "services": [
                        {
                            "name": "test-guides",
                            "service": "agentplane.docs.DocsService",
                            "url": f"http://docs.{cluster.namespace}.svc.cluster.local:{port}",
                        }
                    ]
                }
            )
            response = json.loads(
                await cluster.kubectl(
                    *args, "env", f"AGENTPLANE_RPC_SERVICES={rpc}", CLI, "rpc", "test-guides", "GetGuide", "{}"
                )
            )
            index = await cluster.kubectl(*args, CLI, "guide", "/index.md")
            assert response["path"] == "/index.md"
            assert response["markdown"].strip() == index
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


if __name__ == "__main__":
    pytest_bazel.main()
