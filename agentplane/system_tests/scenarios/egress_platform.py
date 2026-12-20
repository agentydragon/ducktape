"""Kubernetes and proxy observations shared by App-backed and native Egress scenarios."""

from __future__ import annotations

import secrets
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from datetime import UTC, datetime

from tenacity import AsyncRetrying, stop_after_delay, wait_fixed

from agentplane.egress.api.admin.egress_admin_pb2 import Decision
from agentplane.egress.resources import placeholder_of
from agentplane.environments.v1 import environment_service_pb2
from agentplane.system_tests.driver import egress_decisions
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.tracing import tracer
from cluster.cdk8s.agentplane.namespaces import kubernetes_accounts_namespace

# Generated protocol stubs import protobuf types that mypy resolves through direct deps.
# gazelle:include_dep @pypi//protobuf

KUBERNETES_HOST = "kubernetes.default.svc.cluster.local"
UNLISTED_HOST = "example.com"
DECISION_SECONDS = 30.0
BINDING_SECONDS = 60.0


async def decision_for(
    cluster: Cluster,
    sandbox: environment_service_pb2.EnvironmentDescriptor,
    host: str,
    *,
    reader_svid_secret: str,
    after: datetime | None = None,
) -> Decision:
    """The newest decision for this live Sandbox Identity about `host`, after `after`."""
    with tracer.start_as_current_span(
        "system_test.egress.proxy_decision", record_exception=False, set_status_on_exception=False
    ):
        assert sandbox.identity_name
        assert sandbox.identity_uid
        async with egress_decisions.watch_client(cluster, svid_secret=reader_svid_secret) as stub:
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(DECISION_SECONDS), wait=wait_fixed(1), reraise=True
            ):
                with attempt:
                    decisions = await egress_decisions.snapshot_exact_identity(stub, sandbox.identity_uid)
                    for decision in reversed(decisions):
                        if decision.host == host and (after is None or decision.at.ToDatetime(tzinfo=UTC) > after):
                            return decision
                    raise AssertionError(
                        f"no decision about {host} after {after}; the history contains {[d.host for d in decisions]}"
                    )
    raise AssertionError("unreachable: reraise=True either returns a decision or raises")


async def wait_for_kubernetes_probe(
    execute: Callable[..., Awaitable[str]], *, configmap: str, namespace: str, value: str, credential: str
) -> None:
    """Read through the caller's own proxy until it serves this exact account grant."""
    async for attempt in AsyncRetrying(stop=stop_after_delay(BINDING_SECONDS), wait=wait_fixed(1), reraise=True):
        with attempt:
            actual = await execute(
                "kubectl",
                f"--server=https://{KUBERNETES_HOST}",
                f"--token={placeholder_of(credential)}",
                "--request-timeout=5s",
                "get",
                "configmap",
                configmap,
                "-n",
                namespace,
                "-o",
                "jsonpath={.data.value}",
            )
            assert actual == value, "the caller's proxy has not served the expected private ConfigMap"


@asynccontextmanager
async def standing_account(cluster: Cluster, account: str, policy_set: str) -> AsyncIterator[PolicyObjects]:
    """Provision the same independent account, credential and use set as the staging chart."""
    account_namespace = kubernetes_accounts_namespace(cluster.namespace)
    await cluster.kubectl(
        "create",
        "-n",
        account_namespace,
        "-f",
        "-",
        body={"apiVersion": "v1", "kind": "ServiceAccount", "metadata": {"name": account}},
    )
    try:
        async with PolicyObjects(cluster=cluster) as policies:
            await policies.create_egress_credential(
                policy_set,
                {
                    "description": f"Impersonate {account_namespace}/{account}.",
                    "source": {"kubernetesServiceAccount": {"namespace": account_namespace, "name": account}},
                    "targets": [{"header": "Authorization", "method": "schemeToken", "scheme": "Bearer"}],
                },
            )
            await policies.create_set(
                policy_set,
                [
                    {
                        "type": "egress",
                        "hosts": [KUBERNETES_HOST],
                        "clusterInternal": True,
                        "credentialRef": {"name": policy_set},
                    }
                ],
            )
            yield policies
    finally:
        await cluster.kubectl(
            "delete", "serviceaccount", account, "-n", account_namespace, "--ignore-not-found", "--wait=true"
        )


@asynccontextmanager
async def create_kubernetes_probe(
    cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor
) -> AsyncIterator[tuple[str, str, str, str, str]]:
    """Create a private ConfigMap and grant its exact get permission through the Sandbox Identity."""
    assert view.identity_name
    suffix = secrets.token_hex(4)
    name = f"{view.name}-kubernetes-probe"
    policy_set = f"k8s-probe-{suffix}"
    account_namespace = kubernetes_accounts_namespace(cluster.namespace)
    account = f"probe-{suffix}"
    value = secrets.token_urlsafe(32)
    named_metadata = {"namespace": cluster.namespace, "name": name}
    async with standing_account(cluster, account, policy_set) as policies:
        try:
            await cluster.kubectl(
                "create",
                "-f",
                "-",
                body={"apiVersion": "v1", "kind": "ConfigMap", "metadata": named_metadata, "data": {"value": value}},
            )
            await cluster.kubectl(
                "create",
                "-f",
                "-",
                body={
                    "apiVersion": "rbac.authorization.k8s.io/v1",
                    "kind": "Role",
                    "metadata": named_metadata,
                    "rules": [
                        {"apiGroups": [""], "resources": ["configmaps"], "resourceNames": [name], "verbs": ["get"]}
                    ],
                },
            )
            await cluster.kubectl(
                "create",
                "-f",
                "-",
                body={
                    "apiVersion": "rbac.authorization.k8s.io/v1",
                    "kind": "RoleBinding",
                    "metadata": named_metadata,
                    "subjects": [{"kind": "ServiceAccount", "name": account, "namespace": account_namespace}],
                    "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": name},
                },
            )
            # Delete one target after admission to exercise the surviving grant.
            async with PolicyObjects(cluster=cluster) as temporary:
                sibling = await temporary.create_set(
                    f"{policy_set}-missing", [{"type": "egress", "hosts": ["unused.invalid"]}]
                )
                await policies.create_binding(f"{policy_set}-use", sandbox=view, policy_sets=[sibling, policy_set])
            yield name, cluster.namespace, value, account, policy_set
        finally:
            await cluster.kubectl("delete", "rolebinding,role,configmap", name, "--ignore-not-found", "--wait=true")
