"""Runtime proxy reconnect-budget exhaustion with an in-flight central-sampler executor read."""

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
async def test_gateway_retry_exhaustion_reports_unknown_and_accepts_next_input(
    cluster: Cluster, scripted: ScriptedUpstream
) -> None:
    await gateway_recovery.gateway_retry_exhaustion_reports_unknown_and_accepts_next_input(
        cluster, scripted, Executor(template=POD_TEMPLATE, cwd="/state/workspaces/central-gateway-budget")
    )


if __name__ == "__main__":
    pytest_bazel.main()
