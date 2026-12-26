"""Exercise Dispatcher peer recovery after actual Runtime admission."""

from __future__ import annotations

import pytest
import pytest_bazel

from agentplane.system_tests.deployment.stack import Stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.scenarios import dispatcher

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)


@pytest.fixture
def crictl_command(deployment: Stack) -> tuple[str, ...]:
    return (str(deployment.k3s.binary), "crictl")


@pytest.mark.timeout(600)
async def test_replica_dies_after_runtime_admission_and_peer_recovers_session(
    crictl_command: tuple[str, ...], cluster: Cluster
) -> None:
    await dispatcher.replica_dies_after_runtime_admission_and_peer_recovers_session(crictl_command, cluster)


if __name__ == "__main__":
    pytest_bazel.main()
