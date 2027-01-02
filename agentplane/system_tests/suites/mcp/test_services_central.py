"""App-free central sampler service scenarios on the native fixture identity."""

from __future__ import annotations

import pytest
import pytest_bazel

from agentplane.system_tests.deployment.stack import StackInputs
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import POD
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.native_platform import NativePlatformClients
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios import central_sampler

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep //agentplane/system_tests/deployment:scripted_pytest_plugin
# gazelle:include_dep //agentplane/system_tests/driver:native_fixtures
pytest_plugins = (
    "agentplane.system_tests.deployment.pytest_plugin",
    "agentplane.system_tests.deployment.scripted_pytest_plugin",
    "agentplane.system_tests.driver.native_fixtures",
)


@pytest.mark.scripted_model
@pytest.mark.timeout(600)
async def test_pod_central_sampler_exec_resumes_after_environment_suspend_resume(
    cluster: Cluster, native_platform: NativePlatformClients, scripted: ScriptedUpstream, stack_inputs: StackInputs
) -> None:
    selected_model_ids = stack_inputs.fixture.selected_model_ids
    if selected_model_ids is None or selected_model_ids.central_sampler is None:
        raise ValueError("central sampler fixture is missing its selected model ID")
    await central_sampler.pod_exec_session_rebinds_after_environment_suspend_resume(
        cluster,
        native_platform.environment,
        scripted,
        Executor(backend=POD, cwd="/state/workspaces/central-resume"),
        selected_model_ids.central_sampler,
    )


@pytest.mark.scripted_model
@pytest.mark.timeout(600)
async def test_central_sampler_without_environment_uses_process_tools_after_restart(
    cluster: Cluster, scripted: ScriptedUpstream, stack_inputs: StackInputs
) -> None:
    selected_model_ids = stack_inputs.fixture.selected_model_ids
    if selected_model_ids is None or selected_model_ids.central_sampler is None:
        raise ValueError("central sampler fixture is missing its selected model ID")
    await central_sampler.session_without_environment_uses_process_tools(
        cluster, scripted, selected_model_ids.central_sampler
    )


if __name__ == "__main__":
    pytest_bazel.main()
