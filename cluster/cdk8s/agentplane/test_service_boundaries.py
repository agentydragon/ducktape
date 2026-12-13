"""Staging manifests keep each service to its own data and authority: History owns its database, the Sandbox
Controller owns environment management, and Notifications never calls the app."""

from typing import Any
from urllib.parse import urlsplit

import pytest_bazel
from more_itertools import one

from agentplane.crd_group import GROUP
from cluster.cdk8s.agent_rbac_test_support import Permission, Rbac, uncovered
from cluster.cdk8s.agentplane import app, history_service, notifications, sandbox_controller
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.testing.manifests import find_resource


def test_history_service_uses_sandbox_database(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", history_service.NAME)
    namespace = deployment["metadata"]["namespace"]
    pod = deployment["spec"]["template"]["spec"]
    service = one(container for container in pod["containers"] if container["name"] == history_service.NAME)
    url = one(var for var in service["env"] if var["name"] == "AGENTPLANE_HISTORY_SERVICE_DATABASE_URL")
    ref = url["valueFrom"]["secretKeyRef"]
    credentials = one(
        obj["spec"]["target"]["template"]["data"]
        for obj in staging_manifests
        if obj["kind"] == "ExternalSecret"
        and obj["spec"].get("target", {}).get("name", obj["metadata"]["name"]) == ref["name"]
        and obj["metadata"]["namespace"] == namespace
    )
    database = find_resource(staging_manifests, "Database", "sandbox-service", namespace=namespace)
    uri = urlsplit(credentials[ref["key"]])
    assert uri.path == f"/{database['spec']['name']}" == "/sandbox_service"
    assert uri.username == database["spec"]["owner"]


def test_deployments_have_no_sandbox_cr_grants(catalog_manifests: list[dict[str, Any]]) -> None:
    rbac = Rbac(catalog_manifests)
    for deployment in catalog_manifests:
        if deployment["kind"] != "Deployment":
            continue
        namespace = deployment["metadata"]["namespace"]
        account = deployment["spec"]["template"]["spec"].get("serviceAccountName", "default")
        grants = rbac.identity("ServiceAccount", account, namespace)
        # Include wildcard and name-scoped grants, even across namespace boundaries.
        forbidden = {
            grant
            for grant in grants
            for resource in ("sandboxes", "sandboxes/status", "sandboxes/finalizers")
            if grant.covers(Permission(grant.namespace, GROUP, resource, grant.verb, grant.name))
        }
        assert not forbidden, (deployment["metadata"]["name"], account, forbidden)


def test_only_environments_receives_record_database_credentials(staging_manifests: list[dict[str, Any]]) -> None:
    consumers = set()
    for deployment in staging_manifests:
        if deployment["kind"] != "Deployment":
            continue
        pod = deployment["spec"]["template"]["spec"]
        secrets = {volume.get("secret", {}).get("secretName") for volume in pod.get("volumes", [])}
        for volume in pod.get("volumes", []):
            secrets.update(
                source.get("secret", {}).get("name") for source in volume.get("projected", {}).get("sources", [])
            )
        for container in [*pod.get("initContainers", []), *pod["containers"]]:
            secrets.update(
                entry.get("valueFrom", {}).get("secretKeyRef", {}).get("name") for entry in container.get("env", [])
            )
            secrets.update(source.get("secretRef", {}).get("name") for source in container.get("envFrom", []))
        if Database.ENVIRONMENTS.secret_name in secrets:
            consumers.add(deployment["metadata"]["name"])
    assert consumers == {sandbox_controller.NAME}


def test_app_environment_management_authority(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", app.NAME)
    namespace = deployment["metadata"]["namespace"]
    account = deployment["spec"]["template"]["spec"]["serviceAccountName"]
    grants = Rbac(staging_manifests).identity("ServiceAccount", account, namespace)
    console = Permission(namespace, "subresources.kubevirt.io", "virtualmachineinstances/console", "get")
    assert not uncovered({console}, grants)
    assert not {
        grant for grant in grants if grant.covers(Permission(grant.namespace, "", "pods", grant.verb, grant.name))
    }


def test_notifications_have_their_own_account_without_app_egress(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", notifications.NAME)["spec"]["template"]["spec"]
    assert pod["serviceAccountName"] == notifications.NAME
    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", notifications.NAME)["spec"]
    assert not any(
        target["matchLabels"].get("app.kubernetes.io/name") == app.NAME
        for rule in policy["egress"]
        for target in rule.get("toEndpoints", [])
    )


if __name__ == "__main__":
    pytest_bazel.main()
