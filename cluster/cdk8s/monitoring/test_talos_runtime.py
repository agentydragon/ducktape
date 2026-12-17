"""Check that the runtime alert detects missing cgroups even when the scrape succeeds."""

import pytest_bazel
from cdk8s import App
from more_itertools import one

from cluster.cdk8s.monitoring import alloy
from cluster.cdk8s.testing.promtool import PromtoolRules


def test_runtime_coverage(promtool: PromtoolRules, scratch_app: App) -> None:
    rule = one(m for m in alloy.chart(scratch_app).to_json() if m["kind"] == "PrometheusRule")
    promtool("ducktape/cluster/cdk8s/monitoring/testdata/talos_runtime.yaml", {"runtime.yaml": rule["spec"]})


if __name__ == "__main__":
    pytest_bazel.main()
