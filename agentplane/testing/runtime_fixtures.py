"""Opt-in fixtures for tests that need the production Go Runtime."""

from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.failure_journal import FailureEvidence, pytest_runtest_makereport
from agentplane.env.e2e.testing.fixtures import config, endpoint, harness, model, runner_gateway, spec, workspace
from agentplane.env.e2e.testing.gateway import Gateway
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.e2e.testing.runtime_with_history import run_runtime_with_history
from agentplane.history_service.testing.go_service import GoHistoryService


@pytest.fixture
async def runner(
    request: pytest.FixtureRequest,
    config: RunnerTestConfig,
    runner_gateway: Gateway,
    history_service: GoHistoryService,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    environment_control: EnvironmentControlClient,
    tmp_path: Path,
) -> AsyncIterator[RunningRunner]:
    """The production Go Runtime as `environment`'s, controlled through the Environments proxy; it still
    pushes its journal directly to the Go History Service ingress. Failed tests retain native
    evidence."""
    async with run_runtime_with_history(
        config,
        runner_gateway,
        history_service,
        environment,
        gateway_service.environment_service,
        environment_control,
        api=history_service.api,
        policy_controller=gateway_service.policy_controller,
        directory=tmp_path,
    ) as started:
        yield started
        if (evidence := FailureEvidence.for_failed_call(request)) is not None:
            await evidence.preserve_runner(started)


__all__ = [
    "config",
    "endpoint",
    "harness",
    "model",
    "pytest_runtest_makereport",
    "runner",
    "runner_gateway",
    "spec",
    "workspace",
]
