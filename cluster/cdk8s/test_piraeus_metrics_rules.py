"""Run the Piraeus alert rule against a roaming node going offline and online."""

import pytest_bazel
from cdk8s import App

from cluster.cdk8s import piraeus
from cluster.cdk8s.testing.manifests import find_resource
from cluster.cdk8s.testing.promtool import PromtoolRules

pytest_plugins = ("cluster.cdk8s.testing.promtool",)


def test_roaming_piraeus_alerts(scratch_app: App, promtool: PromtoolRules) -> None:
    rule = find_resource(piraeus.cluster_chart(scratch_app).to_json(), "PrometheusRule", "piraeus-lvm-metrics-rugged")
    promtool("ducktape/cluster/cdk8s/testdata/piraeus_roaming_rules.yaml", {"piraeus.yaml": rule["spec"]})


if __name__ == "__main__":
    pytest_bazel.main()
