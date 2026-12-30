import pytest_bazel

from cluster.cdk8s import node_scheduling
from cluster.cdk8s.talos_cloud_controller_manager import load_release


def test_release_tolerates_the_control_plane_taint_other_charts_tolerate() -> None:
    """The shared release file spells the toleration out; Terraform cannot import the constant."""
    expected = node_scheduling.CONTROL_PLANE_TOLERATION
    assert {"key": expected.key, "operator": expected.operator, "effect": expected.effect} in load_release()["values"][
        "tolerations"
    ]


if __name__ == "__main__":
    pytest_bazel.main()
