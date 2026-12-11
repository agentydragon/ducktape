"""Continuity through PolicyService and workload receiver rolls in a native Pod stack."""

import pytest
import pytest_bazel

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_platform import native_platform_clients
from agentplane.system_tests.driver.native_sandbox import native_sandbox_scope
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios import workload_reader_roll

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)


@pytest.mark.scripted_model
async def test_a_live_session_continues_after_the_workload_reader_roll(
    cluster: Cluster, scripted: ScriptedUpstream
) -> None:
    async with native_platform_clients(cluster) as platform, native_sandbox_scope(cluster, platform) as create:
        await workload_reader_roll.live_session_continues_after_the_reader_roll(cluster, platform, create, scripted)


if __name__ == "__main__":
    pytest_bazel.main()
