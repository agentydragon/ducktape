"""Staging manifests keep each service to its own data and authority: History owns its database, the Sandbox
Controller and Sessions serve environment management, and Notifications never calls the app."""

import re
from collections.abc import Callable
from dataclasses import replace
from typing import Any
from urllib.parse import urlsplit

import pytest_bazel
from cdk8s import App, Chart
from more_itertools import one

from agentplane.crd_group import GROUP
from cluster.cdk8s.agent_rbac_test_support import Permission, Rbac, uncovered
from cluster.cdk8s.agentplane import (
    app,
    central_sampler,
    database,
    github_observer,
    history_service,
    runner_gateway,
    staging,
)
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.cnpg import cluster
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


def test_deployments_have_no_sandbox_cr_grants(staging_manifests: list[dict[str, Any]]) -> None:
    rbac = Rbac(staging_manifests)
    for deployment in staging_manifests:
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


def test_only_management_replicas_receive_record_database_credentials(staging_manifests: list[dict[str, Any]]) -> None:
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
        assert Database.ENVIRONMENTS.secret_name not in secrets
        if Database.SESSION_DISPATCHER.secret_name in secrets:
            consumers.add(deployment["metadata"]["name"])
    assert consumers == {runner_gateway.NAME}


def test_app_environment_management_authority(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", app.NAME)
    namespace = deployment["metadata"]["namespace"]
    account = deployment["spec"]["template"]["spec"]["serviceAccountName"]
    grants = Rbac(staging_manifests).identity("ServiceAccount", account, namespace)
    console = Permission(namespace, "subresources.kubevirt.io", "virtualmachineinstances/console", "get")
    instance = Permission(namespace, "kubevirt.io", "virtualmachineinstances", "get")
    assert not uncovered({console, instance}, grants)
    assert not {
        grant for grant in grants if grant.covers(Permission(grant.namespace, "", "pods", grant.verb, grant.name))
    }


def test_notifications_have_their_own_account_without_app_egress(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", github_observer.NAME)["spec"]["template"]["spec"]
    assert pod["serviceAccountName"] == github_observer.NAME
    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", github_observer.NAME)["spec"]
    assert not any(
        target["matchLabels"].get("app.kubernetes.io/name") == app.NAME
        for rule in policy["egress"]
        for target in rule.get("toEndpoints", [])
    )


def test_http_body_monitor_login(staging_manifests: list[dict[str, Any]]) -> None:
    namespace = "agentplane-staging"
    postgres = find_resource(staging_manifests, "Cluster", "postgres", namespace=namespace)
    role = one(role for role in postgres["spec"]["managed"]["roles"] if role["name"] == "http_body_monitor")
    assert role == {
        "name": "http_body_monitor",
        "ensure": "present",
        "inherit": True,
        "inRoles": ["pg_monitor"],
        "login": True,
        "passwordSecret": {"name": "postgres-http-body-monitor"},
    }
    credentials = find_resource(staging_manifests, "ExternalSecret", "postgres-http-body-monitor", namespace=namespace)
    template = credentials["spec"]["target"]["template"]
    uri = urlsplit(template["data"]["uri"])
    assert (uri.scheme, uri.hostname, uri.port, uri.path) == (
        "postgresql",
        "postgres-rw.agentplane-staging.svc",
        5432,
        "/postgres",
    )
    assert uri.username == role["name"]
    assert uri.password == "{{ .password }}"
    assert template["metadata"]["labels"] == {"cnpg.io/reload": "true"}
    assert not any(doc["kind"] == "Database" and doc["spec"].get("owner") == role["name"] for doc in staging_manifests)


def test_http_body_monitor_login_is_opt_in(scratch_app_factory: Callable[[], App]) -> None:
    chart = Chart(scratch_app_factory(), "default-database")
    env = replace(staging.ENV, namespace="agentplane-test", central_sampler=None)
    database.Db(chart, "db", env, database.DbProps(instances=1, wal_archive=False, profile=cluster.OVH_PIRAEUS_SSD))
    documents = chart.to_json()
    postgres = find_resource(documents, "Cluster", "postgres", namespace=env.namespace)
    assert "http_body_monitor" not in {role["name"] for role in postgres["spec"]["managed"]["roles"]}
    assert "postgres-http-body-monitor" not in {doc["metadata"]["name"] for doc in documents}


def test_http_body_monitor_mimir_egress_is_job_only(staging_manifests: list[dict[str, Any]]) -> None:
    namespace = "agentplane-staging"
    marker = "agentplane.allegedly.works/http-body-monitor"
    for service in (central_sampler.NAME, history_service.NAME):
        deployment = find_resource(staging_manifests, "Deployment", service, namespace=namespace)
        assert marker not in deployment["spec"]["template"]["metadata"]["labels"]

        policy = find_resource(
            staging_manifests, "CiliumNetworkPolicy", f"http-body-monitor-{service}", namespace=namespace
        )
        assert policy["spec"]["endpointSelector"] == {
            "matchLabels": {
                marker: "true",
                "app.kubernetes.io/name": service,
                "io.cilium.k8s.policy.serviceaccount": service,
            }
        }
        rule = one(policy["spec"]["egress"])
        assert rule["toEndpoints"] == [
            {
                "matchLabels": {
                    "k8s:io.kubernetes.pod.namespace": "monitoring",
                    "app.kubernetes.io/component": "gateway",
                    "app.kubernetes.io/instance": "mimir",
                    "app.kubernetes.io/name": "mimir",
                }
            }
        ]
        port_rule = one(rule["toPorts"])
        assert port_rule["ports"] == [{"port": "8080", "protocol": "TCP"}]
        request = one(port_rule["rules"]["http"])
        assert re.fullmatch(request["method"], "GET")
        assert not re.fullmatch(request["method"], "POST")
        assert re.fullmatch(request["path"], "/prometheus/api/v1/query?query=up")
        assert not re.fullmatch(request["path"], "/prometheus/api/v1/query_range?query=up")
        assert not re.fullmatch(request["path"], "/api/v1/push")


if __name__ == "__main__":
    pytest_bazel.main()
