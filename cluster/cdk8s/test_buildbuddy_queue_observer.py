"""The observer's deployment, scrape interval, and network boundary are operational contracts."""

from typing import Any, cast

import pytest_bazel
from cdk8s import App

from cluster.cdk8s import buildbuddy_queue_observer
from cluster.cdk8s.testing.manifests import find_resource


def _resource(kind: str, name: str) -> dict[str, Any]:
    return cast(
        dict[str, Any],
        find_resource(buildbuddy_queue_observer.chart(App()).to_json(), kind, name, namespace="buildbuddy-executor"),
    )


def test_single_read_only_replica_uses_existing_api_key() -> None:
    deployment = _resource("Deployment", buildbuddy_queue_observer.NAME)
    assert deployment["spec"]["replicas"] == 1
    pod = deployment["spec"]["template"]["spec"]
    assert pod["automountServiceAccountToken"] is False
    assert pod["securityContext"]["runAsNonRoot"] is True
    assert pod["securityContext"]["seccompProfile"] == {"type": "RuntimeDefault"}
    container = pod["containers"][0]
    assert container["resources"]["requests"] == {"cpu": "50m", "memory": "128Mi"}
    assert container["env"] == [
        {"name": "BUILDBUDDY_API_KEY", "valueFrom": {"secretKeyRef": {"name": "buildbuddy-api-key", "key": "api-key"}}}
    ]
    assert container["readinessProbe"]["httpGet"] == {"path": "/healthz", "port": "metrics"}


def test_service_monitor_scrapes_the_named_http_port_every_15_seconds() -> None:
    service = _resource("Service", buildbuddy_queue_observer.NAME)
    assert service["spec"]["ports"] == [{"name": "metrics", "port": 8080, "targetPort": 8080, "protocol": "TCP"}]
    monitor = _resource("ServiceMonitor", buildbuddy_queue_observer.NAME)
    assert monitor["spec"]["selector"]["matchLabels"] == {"app.kubernetes.io/name": buildbuddy_queue_observer.NAME}
    assert monitor["spec"]["endpoints"] == [{"port": "metrics", "interval": "15s"}]


def test_network_policy_only_allows_buildbuddy_https_and_dns() -> None:
    policy = _resource("CiliumNetworkPolicy", buildbuddy_queue_observer.NAME)["spec"]
    fqdn_rules = [rule["toFQDNs"] for rule in policy["egress"] if "toFQDNs" in rule]
    assert fqdn_rules == [[{"matchName": "app.buildbuddy.io"}]]
    assert len(policy["egress"]) == 2


if __name__ == "__main__":
    pytest_bazel.main()
