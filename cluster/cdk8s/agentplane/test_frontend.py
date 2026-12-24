"""Static files share the API origin without inheriting its credentials or access."""

from typing import Any

import pytest_bazel
from more_itertools import one

from cluster.cdk8s.agentplane import app, frontend, staging
from cluster.cdk8s.testing.manifests import find_resource


def test_static_routes_leave_api_and_auth_on_the_app(staging_manifests: list[dict[str, Any]]) -> None:
    routes = [doc for doc in staging_manifests if doc["kind"] == "HTTPRoute"]
    static = one(doc for doc in routes if doc["metadata"]["name"] == frontend.NAME)
    api = one(doc for doc in routes if doc["metadata"]["name"] == app.NAME)
    assert static["spec"]["hostnames"] == api["spec"]["hostnames"]
    rule = one(static["spec"]["rules"])
    assert one(rule["backendRefs"])["name"] == frontend.service(staging.ENV.namespace).name
    assert {m["path"]["value"] for m in rule["matches"] if m["path"]["type"] == "Exact"} == {
        "/",
        "/index.html",
        "/main.js",
        "/main.css",
        "/sw.js",
        "/favicon.svg",
    }
    assert {m["path"]["value"] for m in rule["matches"] if m["path"]["type"] == "PathPrefix"} == {"/chunks"}
    # API URLs and auth keep their current public paths, including long-lived streams.
    api_rule = one(api["spec"]["rules"])
    assert not api_rule.get("matches")
    assert one(api_rule["backendRefs"])["name"] == app.service(staging.ENV.namespace).name
    assert api_rule["timeouts"]["request"] == "3600s"


def test_frontend_has_no_runtime_credentials_and_reaches_only_its_peers(
    staging_manifests: list[dict[str, Any]],
) -> None:
    pod = find_resource(staging_manifests, "Deployment", frontend.NAME)["spec"]["template"]["spec"]
    account = find_resource(staging_manifests, "ServiceAccount", frontend.NAME)
    assert pod["automountServiceAccountToken"] is False
    assert account["automountServiceAccountToken"] is False
    assert not pod.get("initContainers")
    container = one(pod["containers"])
    assert not container.get("env")
    assert not container.get("envFrom")
    assert container["securityContext"]["readOnlyRootFilesystem"] is True
    assert container["securityContext"]["allowPrivilegeEscalation"] is False
    assert container["securityContext"]["capabilities"]["drop"] == ["ALL"]
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {mount["mountPath"]: volumes[mount["name"]] for mount in container["volumeMounts"]}
    assert set(mounts) == {"/tmp", "/etc/nginx/peers"}
    assert "emptyDir" in mounts["/tmp"]
    assert mounts["/etc/nginx/peers"]["configMap"]["name"] == frontend.peers(staging.ENV.namespace).name
    assert not any(
        subject["kind"] == "ServiceAccount" and subject["name"] == frontend.NAME
        for doc in staging_manifests
        if doc["kind"] in {"RoleBinding", "ClusterRoleBinding"}
        for subject in doc.get("subjects", [])
    )
    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", frontend.NAME)["spec"]
    own_pods = policy["endpointSelector"]["matchLabels"]
    dns, peers = policy["egress"]
    assert one(dns["toEndpoints"])["matchLabels"]["k8s-app"] == "kube-dns"
    assert {port["port"] for rule in dns["toPorts"] for port in rule["ports"]} == {"53"}
    # The peers are this policy's own Pods, on the port it admits them to.
    assert one(peers["toEndpoints"])["matchLabels"].items() >= own_pods.items()
    gateway, peer_ingress = policy["ingress"]
    assert gateway["fromEntities"] == ["ingress"]
    assert one(peer_ingress["fromEndpoints"])["matchLabels"].items() >= own_pods.items()
    assert peer_ingress["toPorts"] == peers["toPorts"] == gateway["toPorts"]


def test_frontend_peers_resolve_to_every_frontend_pod(staging_manifests: list[dict[str, Any]]) -> None:
    peers = frontend.peers(staging.ENV.namespace)
    service = find_resource(staging_manifests, "Service", peers.name)["spec"]
    assert service["clusterIP"] == "None"
    assert service["selector"] == find_resource(staging_manifests, "Service", frontend.NAME)["spec"]["selector"]
    conf = find_resource(staging_manifests, "ConfigMap", peers.name)["data"]["peers.conf"]
    assert f"server {peers.authority} resolve;" in conf


def test_hostname_spread_names_existing_deployments(staging_manifests: list[dict[str, Any]]) -> None:
    deployments = {doc["metadata"]["name"] for doc in staging_manifests if doc["kind"] == "Deployment"}
    assert staging.ENV.hostname_spread_services <= deployments


if __name__ == "__main__":
    pytest_bazel.main()
