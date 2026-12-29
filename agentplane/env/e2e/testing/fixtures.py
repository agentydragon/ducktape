"""Reusable runner fixtures and test helpers.

Keep these in a normal module so other packages can register the fixtures without
importing this package's conftest; tests can import helper types here directly.
"""

from __future__ import annotations

import os
from collections.abc import AsyncIterator, Sequence
from dataclasses import replace
from pathlib import Path
from typing import Any, cast

import pytest

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.driver import RunnerDriver, running
from agentplane.env.e2e.testing.failure_journal import FailureEvidence
from agentplane.env.e2e.testing.gateway import Gateway, serve_gateway
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.native.claude.testing.messages import AnthropicMessages
from agentplane.env.native.codex.testing.responses import OpenAIResponses
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService, go_history_service
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import session_pb2
from agentplane.testing.claude_model import ClaudeModel
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.scripted_model import ScriptedModel

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf


def _harnesses() -> tuple[session_pb2.Harness, ...]:
    selected = os.environ.get("AGENTPLANE_E2E_TEST_HARNESS")
    if selected is None:
        return (session_pb2.HARNESS_CLAUDE, session_pb2.HARNESS_CODEX)
    if selected == "claude":
        return (session_pb2.HARNESS_CLAUDE,)
    if selected == "codex":
        return (session_pb2.HARNESS_CODEX,)
    raise ValueError(f"unsupported AGENTPLANE_E2E_TEST_HARNESS {selected!r}")


_HARNESSES = _harnesses()


@pytest.fixture(
    params=_HARNESSES, ids=["claude" if harness == session_pb2.HARNESS_CLAUDE else "codex" for harness in _HARNESSES]
)
def harness(request: pytest.FixtureRequest) -> session_pb2.Harness:
    return cast(session_pb2.Harness, request.param)


ModelEndpoint = AnthropicMessages | OpenAIResponses


@pytest.fixture
async def endpoint(harness: session_pb2.Harness) -> AsyncIterator[ModelEndpoint]:
    server: ModelEndpoint = AnthropicMessages() if harness == session_pb2.HARNESS_CLAUDE else OpenAIResponses()
    await server.start()
    try:
        yield server
    finally:
        await server.stop()


@pytest.fixture
def model(harness: session_pb2.Harness, endpoint: ModelEndpoint) -> ScriptedModel[Any]:
    if harness == session_pb2.HARNESS_CLAUDE:
        assert isinstance(endpoint, AnthropicMessages)
        return ClaudeModel(endpoint)
    if harness == session_pb2.HARNESS_CODEX:
        assert isinstance(endpoint, OpenAIResponses)
        return CodexModel(endpoint)
    raise ValueError(f"unsupported {harness=}")


@pytest.fixture
def workspace(tmp_path: Path) -> Path:
    root = tmp_path / "workspace"
    root.mkdir()
    return root


@pytest.fixture
def history_writer_namespaces(environment: EnvironmentCluster) -> Sequence[str]:
    return (environment.namespace, WRITER.namespace)


@pytest.fixture
async def history_service(
    service_history_db_url: str,
    api_server: KubernetesApiServer,
    history_certificate_crd: None,
    history_writer_namespaces: Sequence[str],
    runner_gateway: Gateway,
    policy_controllers: PolicyControllers,
    tmp_path: Path,
) -> AsyncIterator[GoHistoryService]:
    async with go_history_service(
        service_history_db_url,
        api=api_server,
        policy_controller=await policy_controllers.serving(
            runner_gateway.environment.namespace,
            workload_readers=frozenset({HISTORY_SERVICE_URI}),
            workload_reader_namespaces={HISTORY_SERVICE_URI: set(history_writer_namespaces)},
        ),
        policy_controllers=policy_controllers,
        directory=tmp_path,
        writer_namespaces=history_writer_namespaces,
        svid_ca=runner_gateway.ca,
    ) as service:
        yield service


@pytest.fixture
def spec(harness: session_pb2.Harness, workspace: Path, environment: EnvironmentCluster) -> session_pb2.SessionSpec:
    return launches.spec(harness, workspace, environment.identity)


@pytest.fixture
def config(
    harness: session_pb2.Harness, endpoint: ModelEndpoint, environment: EnvironmentCluster, tmp_path: Path
) -> RunnerTestConfig:
    return launches.config(
        harness,
        endpoint.origin,
        environment_identity=environment.identity,
        state_dir=tmp_path / "state",
        home=tmp_path / "home",
    )


@pytest.fixture
async def runner(
    request: pytest.FixtureRequest, config: RunnerTestConfig, runner_gateway: Gateway, history_service: GoHistoryService
) -> AsyncIterator[RunningRunner]:
    """The production Go runner, pushing its journal to the Go History Service ingress."""
    launched = replace(config, launch=replace(config.launch, environment_identity=runner_gateway.environment.identity))
    async with running(launched, runner_gateway, history_service) as started:
        yield started
        if (evidence := FailureEvidence.for_failed_call(request)) is not None:
            await evidence.preserve_runner(started)


@pytest.fixture
async def runner_gateway(environment: EnvironmentCluster, tmp_path: Path) -> AsyncIterator[Gateway]:
    async with serve_gateway(environment, tmp_path) as gateway:
        yield gateway


@pytest.fixture
def gateway(runner_gateway: Gateway) -> Gateway:
    return runner_gateway


@pytest.fixture
async def driver(runner: RunningRunner, history_service: GoHistoryService) -> AsyncIterator[RunnerDriver]:
    """Drive the running Go executable through its configured control listener."""
    async with RunnerDriver(runner.gateway, history_service.reader) as started:
        yield started
