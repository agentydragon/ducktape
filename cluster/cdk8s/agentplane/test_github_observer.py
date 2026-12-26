"""The service HTTP listener is webhook-only; workload APIs use its gRPC listener."""

from typing import Any

import pytest_bazel
import yaml
from more_itertools import one
from python.runfiles import Runfiles

from cluster.cdk8s.agentplane import (
    actions as action_service,
    github_observer,
    mounted_settings,
    session_dispatcher,
    staging,
    workload_tls,
)
from cluster.cdk8s.testing.manifests import find_resource


def test_public_github_observer_routes_are_webhook_only(staging_manifests: list[dict[str, Any]]) -> None:
    rules = [
        rule
        for doc in staging_manifests
        if doc["kind"] == "HTTPRoute"
        for rule in doc["spec"]["rules"]
        if any(backend["name"] == github_observer.NAME for backend in rule.get("backendRefs", []))
    ]
    rule = one(rules)
    assert rule["matches"] == [{"path": {"type": "Exact", "value": "/v1/webhooks/github"}}]
    assert all(filter_["type"] == "ResponseHeaderModifier" for filter_ in rule.get("filters", []))


def test_only_staging_github_observer_admits_gateway(staging_manifests: list[dict[str, Any]]) -> None:
    endpoint = github_observer.webhook_service(staging.ENV.namespace)
    ingress = [
        rule
        for doc in staging_manifests
        if doc["kind"] == "CiliumNetworkPolicy"
        and doc["spec"]["endpointSelector"].get("matchLabels") == endpoint.pods.selector
        for rule in doc["spec"].get("ingress", [])
        if "ingress" in rule.get("fromEntities", [])
    ]
    assert one(ingress) == {
        "fromEntities": ["ingress"],
        "toPorts": [{"ports": [{"port": str(endpoint.pod_port), "protocol": "TCP"}]}],
    }


def test_github_credentials_reference_the_staging_secret(
    staging_manifests: list[dict[str, Any]], runfiles: Runfiles
) -> None:
    secret = yaml.safe_load(
        (runfiles.root() / "ducktape/cluster/k8s/agentplane-staging/github-app.sops.yaml").read_text()
    )
    deployment = find_resource(staging_manifests, "Deployment", github_observer.NAME)
    assert deployment["metadata"]["namespace"] == secret["metadata"]["namespace"]
    server = one(c for c in deployment["spec"]["template"]["spec"]["containers"] if c["name"] == github_observer.NAME)
    for variable, key in [
        ("AGENTPLANE_GITHUB_OBSERVER_GITHUB__PRIVATE_KEY", "private-key"),
        ("AGENTPLANE_GITHUB_OBSERVER_GITHUB__WEBHOOK_SECRET", "webhook-secret"),
    ]:
        env = one(item for item in server["env"] if item["name"] == variable)
        ref = env["valueFrom"]["secretKeyRef"]
        assert ref["name"] == secret["metadata"]["name"]
        assert ref["key"] == key
        assert key in secret["stringData"]
        assert not ref.get("optional", False)


def test_github_observer_does_not_mount_service_account_tokens(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", github_observer.NAME)["spec"]["template"]["spec"]
    account = find_resource(staging_manifests, "ServiceAccount", github_observer.NAME)
    assert pod["automountServiceAccountToken"] is False
    assert account["automountServiceAccountToken"] is False


def test_github_observer_exports_metrics_through_otlp(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", github_observer.NAME)
    server = one(c for c in deployment["spec"]["template"]["spec"]["containers"] if c["name"] == github_observer.NAME)
    environment = {item["name"]: item.get("value") for item in server["env"]}
    assert environment["OTEL_METRICS_EXPORTER"] == "otlp"
    assert environment["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] == "cumulative"
    assert environment["OTEL_EXPORTER_OTLP_ENDPOINT"]


def test_github_observer_uses_the_configured_backend_targets(staging_manifests: list[dict[str, Any]]) -> None:
    settings = mounted_settings.github_observer(staging_manifests)
    assert not settings.get("operator_reader_services")
    assert settings["rpc"]["spiffe"]["ca_file"] == workload_tls.TRUST_BUNDLE_FILE
    actions = action_service.service(staging.ENV.namespace)
    assert "actions" not in settings
    dispatcher = session_dispatcher.sessions_service(staging.ENV.namespace)
    assert settings["session_dispatcher"]["target"] == dispatcher.authority
    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", github_observer.NAME)["spec"]
    egress_services = {
        endpoint["matchLabels"].get("app.kubernetes.io/name")
        for rule in policy["egress"]
        for endpoint in rule.get("toEndpoints", [])
    }
    assert actions.name not in egress_services
    assert dispatcher.name in egress_services
    assert "policy-controller" not in egress_services
    deployment = find_resource(staging_manifests, "Deployment", github_observer.NAME)
    pod_labels = deployment["spec"]["template"]["metadata"]["labels"]
    # Include staging policies with broader label selectors, such as telemetry egress.
    assert not any(
        not rule or {"kube-apiserver", "all", "cluster"}.intersection(rule.get("toEntities", []))
        for doc in staging_manifests
        if doc["kind"] == "CiliumNetworkPolicy"
        and doc["metadata"]["namespace"] == staging.ENV.namespace
        and doc["spec"]["endpointSelector"].get("matchLabels", {}).items() <= pod_labels.items()
        for rule in doc["spec"].get("egress", [])
    )
    assert not any(
        endpoint["matchLabels"].get("app.kubernetes.io/name") == "egress"
        for rule in policy["ingress"]
        for endpoint in rule.get("fromEndpoints", [])
    )


if __name__ == "__main__":
    pytest_bazel.main()
