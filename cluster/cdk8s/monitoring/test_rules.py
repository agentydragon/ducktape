"""Exercise the platform monitoring rules with upstream promtool."""

from typing import Any

import pytest
import pytest_bazel
from cdk8s import App

from cluster.cdk8s.monitoring import network_alerts, rules
from cluster.cdk8s.seaweedfs import monitoring as seaweedfs_monitoring
from cluster.cdk8s.testing.promtool import PromtoolRules


@pytest.fixture
def rule_files(scratch_app: App) -> dict[str, dict[str, Any]]:
    return {
        f"{manifest['metadata']['name']}.yaml": manifest["spec"]
        for chart in (
            rules.chart(scratch_app),
            network_alerts.chart(scratch_app),
            seaweedfs_monitoring.chart(scratch_app),
        )
        for manifest in chart.to_json()
        if manifest["kind"] == "PrometheusRule"
    }


@pytest.mark.parametrize(
    "case",
    [
        "notification",
        "client_certificate",
        "crossplane",
        "github_quota",
        "disk_usage",
        "io_pressure",
        "network",
        "rendered_branch",
        "alloy_roaming",
        "roaming_node",
        "seaweedfs",
        "talos_system_disk",
    ],
)
def test_prometheus_rules(promtool: PromtoolRules, rule_files: dict[str, dict[str, Any]], case: str) -> None:
    promtool(f"ducktape/cluster/cdk8s/monitoring/testdata/{case}_rules.yaml", rule_files)


if __name__ == "__main__":
    pytest_bazel.main()
