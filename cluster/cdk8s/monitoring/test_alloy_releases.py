"""The two node-local Alloy releases split the nodes between them, and only one is not waited on."""

from typing import Any

import cdk8s
import pytest
import pytest_bazel

from cluster.cdk8s import node_scheduling
from cluster.cdk8s.monitoring import alloy, alloy_endpoints as endpoints
from cluster.cdk8s.testing.manifests import find_resource


def _selects(controller: dict[str, Any], labels: dict[str, str]) -> bool:
    """Whether a DaemonSet with this chart `controller` value would schedule onto a node with `labels`."""
    if any(labels.get(key) != value for key, value in controller.get("nodeSelector", {}).items()):
        return False
    terms = controller.get("affinity", {}).get("nodeAffinity", {}).get("requiredDuringSchedulingIgnoredDuringExecution")
    for term in terms["nodeSelectorTerms"] if terms else []:
        for expression in term["matchExpressions"]:
            assert expression["operator"] == "NotIn"
            if labels.get(expression["key"]) in expression["values"]:
                return False
    return True


@pytest.fixture(scope="module")
def documents() -> list[dict[str, Any]]:
    return cdk8s.Testing.synth(alloy.chart(cdk8s.App()))


@pytest.mark.parametrize(
    "labels",
    [
        {},
        {"kubernetes.io/hostname": "server"},
        node_scheduling.ROAMING_NODE_SELECTOR,
        {**node_scheduling.ROAMING_NODE_SELECTOR, "kubernetes.io/hostname": "laptop"},
    ],
)
def test_each_node_gets_exactly_one_node_local_alloy(documents: list[dict[str, Any]], labels: dict[str, str]) -> None:
    controllers = [
        find_resource(documents, "HelmRelease", name)["spec"]["values"]["controller"]
        for name in (endpoints.NODE_NAME, endpoints.NODE_ROAMING_NAME)
    ]
    assert [_selects(controller, labels) for controller in controllers].count(True) == 1


def test_only_the_roaming_node_release_is_not_waited_on(documents: list[dict[str, Any]]) -> None:
    waited_on = {
        doc["metadata"]["name"]: not (
            doc["spec"].get("install", {}).get("disableWait") and doc["spec"].get("upgrade", {}).get("disableWait")
        )
        for doc in documents
        if doc["kind"] == "HelmRelease"
    }
    assert [name for name, waited in waited_on.items() if not waited] == [endpoints.NODE_ROAMING_NAME]


if __name__ == "__main__":
    pytest_bazel.main()
