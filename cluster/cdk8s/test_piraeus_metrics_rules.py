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


def test_drbd_replica_coverage(runfiles: Runfiles, promtool: PromtoolRules) -> None:
    path = runfiles.root() / "ducktape/cluster/generated/piraeus/cluster/cluster.k8s.yaml"
    manifests = list(yaml.safe_load_all(path.read_text()))
    coverage = find_resource(manifests, "PrometheusRule", "piraeus-drbd-coverage")
    release = find_resource(manifests, "HelmRelease", "linstor-cluster")
    patches = release["spec"]["postRenderers"][0]["kustomize"]["patches"]
    [patch] = [p for p in patches if p["target"]["kind"] == "PrometheusRule"]
    operations = yaml.safe_load(patch["patch"])
    assert operations[:2] == [
        {"op": "test", "path": "/spec/groups/1/name", "value": "drbd.rules"},
        {"op": "test", "path": "/spec/groups/1/rules/7/alert", "value": "drbdResourceWithNoUpToDateReplicas"},
    ]
    expression = operations[2]["value"]
    upstream = {
        "groups": [
            {
                "name": "drbd.rules",
                "rules": [
                    {
                        "alert": "drbdResourceWithNoUpToDateReplicas",
                        "expr": expression,
                        "for": "1m",
                        "labels": {"severity": "critical"},
                    }
                ],
            }
        ]
    }
    promtool(
        "ducktape/cluster/cdk8s/testdata/piraeus_drbd_rules.yaml",
        {"coverage.yaml": coverage["spec"], "upstream.yaml": upstream},
    )


if __name__ == "__main__":
    pytest_bazel.main()
