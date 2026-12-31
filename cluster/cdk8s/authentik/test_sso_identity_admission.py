"""Exercise the SSO Workspace's Identity write boundary against a real API server."""

import asyncio
import os
from pathlib import Path
from typing import Any, cast

import pytest
import pytest_bazel
import yaml
from cdk8s import App, Chart
from kubernetes_asyncio import client as k8s_client
from more_itertools import one
from python.runfiles import Runfiles
from tenacity import AsyncRetrying, retry_if_exception, stop_after_delay, wait_fixed

from agentplane.testing.kubernetes_apiserver import (
    KubernetesApiServer,
    dry_run_admitted,
    kubernetes_api,
    kubernetes_apiserver,
    wait_until_refused,
)
from cluster.cdk8s.authentik.sso_providers import (
    add_identity_access,
    add_identity_admission,
    add_identity_schema_discovery,
)

NAMESPACE = "test-sso-identities"
NAME = "test-declared-identity"
GROUP = "agentplane.m.allegedly.works"
VERSION = "v1alpha1"
RESOURCE = "identities"
EXTERNAL_NAME = "crossplane.io/external-name"
WORKSPACE_NAMESPACE = "test-sso-system"
WORKSPACE_NAME = "test-workspace"
WORKSPACE_USERNAME = f"system:serviceaccount:{WORKSPACE_NAMESPACE}:{WORKSPACE_NAME}"


def identity(name: str, external_name: str | None = None) -> dict[str, Any]:
    metadata: dict[str, Any] = {"name": name, "namespace": NAMESPACE}
    if external_name is not None:
        metadata["annotations"] = {EXTERNAL_NAME: external_name}
    return {
        "apiVersion": f"{GROUP}/{VERSION}",
        "kind": "Identity",
        "metadata": metadata,
        "spec": {"forProvider": {"description": "test identity"}},
    }


def test_sso_workspace_identity_rbac() -> None:
    chart = Chart(App(), "test-sso-identity-rbac")
    add_identity_access(
        chart, namespace=NAMESPACE, name=NAME, workspace_namespace=WORKSPACE_NAMESPACE, workspace_name=WORKSPACE_NAME
    )
    documents = chart.to_json()
    role = one(resource for resource in documents if resource["kind"] == "Role")
    binding = one(resource for resource in documents if resource["kind"] == "RoleBinding")
    assert role["metadata"]["namespace"] == binding["metadata"]["namespace"] == NAMESPACE
    assert role["rules"] == [
        {"apiGroups": [GROUP], "resources": [RESOURCE], "verbs": ["create"]},
        {"apiGroups": [GROUP], "resources": [RESOURCE], "resourceNames": [NAME], "verbs": ["get", "patch", "delete"]},
    ]
    assert binding["roleRef"]["name"] == role["metadata"]["name"]
    assert binding["subjects"] == [
        {"apiGroup": "", "kind": "ServiceAccount", "name": WORKSPACE_NAME, "namespace": WORKSPACE_NAMESPACE}
    ]


async def check_workspace_schema_discovery(server: KubernetesApiServer, crd_name: str) -> None:
    chart = Chart(App(), "test-sso-identity-schema-discovery")
    add_identity_schema_discovery(chart, workspace_namespace=WORKSPACE_NAMESPACE, workspace_name=WORKSPACE_NAME)
    documents = chart.to_json()
    rbac = k8s_client.RbacAuthorizationV1Api(server.api)
    await rbac.create_cluster_role(cast(Any, one(doc for doc in documents if doc["kind"] == "ClusterRole")))
    await rbac.create_cluster_role_binding(
        cast(Any, one(doc for doc in documents if doc["kind"] == "ClusterRoleBinding"))
    )
    secret = "test-unrelated-secret"
    await k8s_client.CoreV1Api(server.api).create_namespaced_secret(
        NAMESPACE, k8s_client.V1Secret(metadata=k8s_client.V1ObjectMeta(name=secret))
    )

    async with kubernetes_api(server.kubeconfig) as workspace:
        workspace.api.set_default_header("Impersonate-User", WORKSPACE_USERNAME)
        extensions = k8s_client.ApiextensionsV1Api(workspace.api)
        # The authorizer may not have observed the binding yet.
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(30),
            wait=wait_fixed(0.1),
            retry=retry_if_exception(lambda err: isinstance(err, k8s_client.ApiException) and err.status == 403),
            reraise=True,
        ):
            with attempt:
                listed = await extensions.list_custom_resource_definition()
        assert crd_name in {item.metadata.name for item in listed.items}
        with pytest.raises(k8s_client.ApiException) as write:
            await extensions.patch_custom_resource_definition(
                crd_name, {"metadata": {"labels": {"test-schema": "modified"}}}, dry_run="All"
            )
        assert write.value.status == 403
        with pytest.raises(k8s_client.ApiException) as read:
            await k8s_client.CoreV1Api(workspace.api).read_namespaced_secret(secret, NAMESPACE)
        assert read.value.status == 403


async def test_sso_workspace_identity_admission() -> None:
    chart = Chart(App(), "test-sso-identity-access")
    add_identity_admission(chart, namespace=NAMESPACE, name=NAME, workspace_username=WORKSPACE_USERNAME)
    documents = chart.to_json()
    policy = one(resource for resource in documents if resource["kind"] == "ValidatingAdmissionPolicy")
    binding = one(resource for resource in documents if resource["kind"] == "ValidatingAdmissionPolicyBinding")
    crd_path = Path(str(Runfiles.CreateOrRaise().Rlocation(os.environ["IDENTITY_CRD"])))
    crd = yaml.safe_load(await asyncio.to_thread(crd_path.read_text))

    async with kubernetes_apiserver() as server:
        # The SSO Workspace can start before the Agentplane provider installs its CRD.
        await server.install_admission_policy(policy, binding, namespaces=[NAMESPACE])
        await server.install_crds(crd)
        await check_workspace_schema_discovery(server, crd["metadata"]["name"])
        async with server.impersonating(WORKSPACE_USERNAME) as api:
            workspace = k8s_client.CustomObjectsApi(api)

            async def create_admitted(name: str, external_name: str | None = None) -> bool:
                return await dry_run_admitted(
                    workspace.create_namespaced_custom_object(
                        GROUP, VERSION, NAMESPACE, RESOURCE, identity(name, external_name), dry_run="All"
                    )
                )

            async def apply(name: str, external_name: str | None = None, *, dry_run: bool = True) -> object:
                # The generated CustomObjectsApi method selects JSON Patch by default.
                query = [("fieldManager", "test-workspace")]
                if dry_run:
                    query.append(("dryRun", "All"))
                return await api.call_api(
                    f"/apis/{GROUP}/{VERSION}/namespaces/{NAMESPACE}/{RESOURCE}/{name}",
                    "PATCH",
                    query_params=query,
                    header_params={"Accept": "application/json", "Content-Type": "application/apply-patch+yaml"},
                    body=identity(name, external_name),
                    auth_settings=["BearerToken"],
                )

            await wait_until_refused(lambda: create_admitted("test-unrelated-identity"))
            assert not await create_admitted(NAME, "test-other-external-name")
            assert not await dry_run_admitted(apply("test-unrelated-identity"))
            assert not await dry_run_admitted(apply(NAME, "test-other-external-name"))
            await apply(NAME, dry_run=False)
            assert await dry_run_admitted(apply(NAME, NAME))
            assert not await dry_run_admitted(apply(NAME, "test-other-external-name"))

        other_actor = k8s_client.CustomObjectsApi(server.api)
        assert await dry_run_admitted(
            other_actor.create_namespaced_custom_object(
                GROUP, VERSION, NAMESPACE, RESOURCE, identity("test-unrelated-identity"), dry_run="All"
            )
        )


if __name__ == "__main__":
    pytest_bazel.main()
