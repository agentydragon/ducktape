"""App-facing fixtures for a real Kubernetes API server and Runner Gateway."""

import asyncio
from collections.abc import AsyncIterator, Iterator, Sequence
from pathlib import Path

import pytest

from agentplane.history_service.testing.go_service import WRITER
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.client import SandboxControlClient
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess, run_dispatcher_with_environment
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from testing.postgres import DatabaseNames, create_temporary_database

DISPATCHER_AUDIENCE = "test-dispatcher"
GATEWAY_AUDIENCE = "test-gateway"
# The app calls the Dispatcher and the Runner proxy.
APP = ServiceAccountRef(namespace="test-app-namespace", name="test-app")


@pytest.fixture
def history_writer_namespaces(sandbox: SandboxCluster) -> Sequence[str]:
    """The Sandbox's runner pushes its journal; scripted writers push as `WRITER`."""
    return (sandbox.namespace, WRITER.namespace)


@pytest.fixture
def dispatcher_database_url(postgres_admin_url: str, database_names: DatabaseNames) -> Iterator[str]:
    with create_temporary_database(postgres_admin_url, database_names()) as url:
        yield url


@pytest.fixture
async def gateway_service(
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    sandbox: SandboxCluster,
    dispatcher_database_url: str,
) -> AsyncIterator[DispatcherProcess]:
    async with run_dispatcher_with_environment(
        api_server.kubeconfig,
        database_url=dispatcher_database_url,
        policy_controller=await policy_controllers.serving(sandbox.namespace),
    ) as service:
        yield service


@pytest.fixture
async def app_token_file(api_server: KubernetesApiServer, tmp_path: Path) -> Path:
    """A valid legacy App bearer used only to prove receiver rejection."""
    token_file = tmp_path / "app-runner-gateway-token"
    await asyncio.to_thread(
        token_file.write_text, await api_server.workload_token(APP, [DISPATCHER_AUDIENCE, GATEWAY_AUDIENCE])
    )
    return token_file


@pytest.fixture
def sandbox_control(gateway_service: DispatcherProcess) -> SandboxControlClient:
    return gateway_service.environment_runtime_client()


@pytest.fixture
async def session_dispatcher(gateway_service: DispatcherProcess) -> AsyncIterator[SessionDispatcherClient]:
    async with SessionDispatcherClient.connect(
        gateway_service.target,
        request_timeout_s=10,
        channel_credentials=gateway_service.service_credentials("spiffe://agentplane/app"),
    ) as client:
        yield client
