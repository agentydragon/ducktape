"""`GOMEMLIMIT` follows the container's own memory limit."""

import pytest
import pytest_bazel
from cdk8s import Size
from cdk8s_plus_34 import ContainerResources, MemoryResources

from cluster.cdk8s.agentplane.service_workload import _go_memory_limit


@pytest.mark.parametrize(
    ("limit", "expected"),
    [(Size.mebibytes(512), "409MiB"), (Size.gibibytes(4), "3276MiB"), (Size.kibibytes(1025 * 1024 + 1), "820MiB")],
)
def test_go_memory_limit_is_a_fraction_of_the_container_limit(limit: Size, expected: str) -> None:
    env = _go_memory_limit(ContainerResources(memory=MemoryResources(limit=limit)))
    assert env["GOMEMLIMIT"].value == expected


def test_go_memory_limit_is_omitted_without_a_container_limit() -> None:
    assert _go_memory_limit(ContainerResources(memory=MemoryResources(request=Size.mebibytes(128)))) == {}


if __name__ == "__main__":
    pytest_bazel.main()
