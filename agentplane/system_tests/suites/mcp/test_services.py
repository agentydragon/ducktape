"""History Service endpoint recovery on the App-backed stack."""

from __future__ import annotations

import pytest
import pytest_bazel

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.sandbox import POD_TEMPLATE
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios import gateway_recovery

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)


@pytest.mark.scripted_model
@pytest.mark.timeout(600)
async def test_deployed_history_endpoint_recovers_after_roll(cluster: Cluster, scripted: ScriptedUpstream) -> None:
    await gateway_recovery.deployed_history_endpoint_recovers_after_roll(
        cluster, scripted, Executor(template=POD_TEMPLATE, cwd="/state/workspaces/central-history-roll")
    )


if __name__ == "__main__":
    pytest_bazel.main()
