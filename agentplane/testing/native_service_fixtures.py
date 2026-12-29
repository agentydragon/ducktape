"""Production service composition without the app or an in-test Kubernetes cluster."""

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AsyncExitStack
from pathlib import Path

import pytest
from python.runfiles import Runfiles

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.env import config_pb2
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.fixtures import config, endpoint, model, spec, workspace
from agentplane.env.e2e.testing.gateway import bind_incarnation
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.env.e2e.testing.model_config import model_config
from agentplane.env.e2e.testing.process_fixtures import RunnerProcess, pid1_container
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    service_database_template,
    service_history_db_url,
)
from agentplane.history_service.testing.go_service import GoHistoryService, go_history_service
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.native_gateway_fixtures import (
    api_server,
    control,
    controller_enabled,
    database_clones,
    database_names,
    dispatcher,
    environment,
    gateway_service,
    kubeconfig,
    policy_controllers,
    postgres_admin_url,
    postgres_container,
    postgres_image,
    runtime_client,
)

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

__all__ = [
    "api_server",
    "config",
    "control",
    "controller_enabled",
    "database_clones",
    "database_names",
    "dispatcher",
    "endpoint",
    "environment",
    "gateway_service",
    "history_certificate_crd",
    "history_service",
    "ingress",
    "kubeconfig",
    "model",
    "policy_controllers",
    "postgres_admin_url",
    "postgres_container",
    "postgres_image",
    "runtime_binary",
    "runtime_client",
    "service_database_template",
    "service_history_db_url",
    "spec",
    "start_runtime",
    "workspace",
]


@pytest.fixture
def runtime_binary() -> Path:
    """The production Runtime executable unless a test module overrides this fixture."""
    return Runfiles.CreateOrRaise().root() / launches.RUNTIME_BINARY


@pytest.fixture
async def history_service(
    service_history_db_url: str,
    api_server: KubernetesApiServer,
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    policy_controllers: PolicyControllers,
    history_certificate_crd: None,
    tmp_path: Path,
) -> AsyncIterator[GoHistoryService]:
    async with go_history_service(
        service_history_db_url,
        api=api_server,
        policy_controller=gateway_service.policy_controller,
        policy_controllers=policy_controllers,
        directory=tmp_path,
        writer_namespaces=(environment.namespace,),
        svid_ca=gateway_service.environment_service.ca,
    ) as service:
        yield service


@pytest.fixture
async def ingress(history_service: GoHistoryService) -> AsyncIterator[config_pb2.Endpoint]:
    async with history_ingress(history_service.ingress_target) as history:
        yield history


@pytest.fixture
async def start_runtime(
    config: RunnerTestConfig,
    control: config_pb2.EnvironmentRuntimeControl,
    ingress: config_pb2.Endpoint,
    gateway_service: DispatcherProcess,
    environment: EnvironmentCluster,
    runtime_binary: Path,
    tmp_path: Path,
) -> AsyncIterator[Callable[[], Awaitable[RunnerProcess]]]:
    process_env = {**config.harness_environment, "ANTHROPIC_AUTH_TOKEN": launches.TOKEN, "OTEL_SDK_DISABLED": "true"}
    remote = gateway_service.environment_runtime_client(request_timeout_s=2)
    controller_credentials = gateway_service.environment_service.channel_credentials(
        "spiffe://agentplane/sandbox-controller"
    )
    async with model_config() as model_endpoint, AsyncExitStack() as processes:
        command = launches.command(
            config, control=control, ingress=ingress, model_config_target=model_endpoint, runner_binary=runtime_binary
        )

        async def stop(process: RunnerProcess) -> None:
            try:
                await process.stop()
            finally:
                await process.close()

        async def start() -> RunnerProcess:
            container = await asyncio.to_thread(pid1_container, command, tmp_path, process_env)
            await asyncio.to_thread(container.__enter__)
            process = RunnerProcess(container)
            processes.push_async_callback(stop, process)
            await bind_incarnation(control, environment.uid, environment.pod_uid, controller_credentials)
            await gateway_service.environment_service.wait_for_runner(remote, environment)
            return process

        yield start
