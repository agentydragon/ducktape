"""Dispatcher scenarios sharing one k3s stack per Bazel shard."""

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
async def test_deployed_dispatcher_wakes_only_opted_in_sandbox_for_app_and_notification_sends(
    crictl_command: tuple[str, ...], cluster: Cluster
) -> None:
    await dispatcher.deployed_dispatcher_wakes_only_opted_in_sandbox_for_app_and_notification_sends(
        crictl_command, cluster
    )


@pytest.mark.timeout(600)
async def test_controller_succession_preserves_runtime(cluster: Cluster) -> None:
    await dispatcher.controller_succession(cluster)


@pytest.mark.timeout(600)
@pytest.mark.parametrize("phase", ["create", "bind", "quiesce", "remove"])
async def test_controller_mid_pass_crash(crictl_command: tuple[str, ...], cluster: Cluster, phase: str) -> None:
    await dispatcher.controller_mid_pass_crash(cluster, crictl_command, phase)


if __name__ == "__main__":
    pytest_bazel.main()
