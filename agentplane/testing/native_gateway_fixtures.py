"""Real Dispatcher, Environments, envtest, Sandbox and PostgreSQL fixtures for native contracts."""

from collections.abc import AsyncIterator, Iterator
from pathlib import Path

import pytest

from agentplane.env import config_pb2
from agentplane.history_service.testing.fixtures import history_policy_controllers as policy_controllers
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import APP_URI, SANDBOX_CONTROLLER_URI
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.client import SandboxControlClient
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess, run_dispatcher_with_environment
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.kubernetes_apiserver_fixtures import api_server, kubeconfig
from agentplane.testing.sandbox_fixtures import sandbox
from testing.postgres import DatabaseNames, create_temporary_database
from testing.postgres_fixtures import (
    database_clones,
    database_names,
    postgres_admin_url,
    postgres_container,
    postgres_image,
)

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

__all__ = [
    "api_server",
    "control",
    "controller_enabled",
    "database_clones",
    "database_names",
    "dispatcher",
    "dispatcher_database_url",
    "gateway_service",
    "kubeconfig",
    "policy_controllers",
    "postgres_admin_url",
    "postgres_container",
    "postgres_image",
    "runtime_client",
    "sandbox",
]


@pytest.fixture
def dispatcher_database_url(postgres_admin_url: str, database_names: DatabaseNames) -> Iterator[str]:
    with create_temporary_database(postgres_admin_url, database_names()) as url:
        yield url


@pytest.fixture
def controller_enabled() -> bool:
    """No Runtime lifecycle caller is authorized unless a contract opts in."""
    return False


@pytest.fixture
async def gateway_service(
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    sandbox: SandboxCluster,
    dispatcher_database_url: str,
    controller_enabled: bool,
) -> AsyncIterator[DispatcherProcess]:
    async with run_dispatcher_with_environment(
        api_server.kubeconfig,
        database_url=dispatcher_database_url,
        policy_controller=await policy_controllers.serving(sandbox.namespace),
        runtime_proxy_controller_callers=(SANDBOX_CONTROLLER_URI,) if controller_enabled else (),
    ) as service:
        yield service


@pytest.fixture
def runtime_client(gateway_service: DispatcherProcess) -> SandboxControlClient:
    return gateway_service.environment_runtime_client()


@pytest.fixture
async def dispatcher(gateway_service: DispatcherProcess) -> AsyncIterator[SessionDispatcherClient]:
    async with SessionDispatcherClient.connect(
        gateway_service.target, request_timeout_s=10, channel_credentials=gateway_service.service_credentials(APP_URI)
    ) as client:
        yield client


@pytest.fixture
def control(
    gateway_service: DispatcherProcess, sandbox: SandboxCluster, tmp_path: Path
) -> config_pb2.EnvironmentRuntimeControl:
    return runtime_control(gateway_service, sandbox, tmp_path)


def runtime_control(
    gateway_service: DispatcherProcess, sandbox: SandboxCluster, tmp_path: Path
) -> config_pb2.EnvironmentRuntimeControl:
    return config_pb2.EnvironmentRuntimeControl(
        listen_address="127.0.0.1:9090",
        security=peertls_config_pb2.Security(
            mode="mtls",
            tls=gateway_service.environment_service.issue_workload_tls(
                sandbox.environment_runtime_identity_uri, tmp_path / f"runtime-tls-{sandbox.pod_uid}"
            ),
        ),
    )
