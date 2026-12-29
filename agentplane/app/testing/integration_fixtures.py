"""Pytest plugin for the app integration suite's real service fixtures."""

from collections.abc import AsyncIterator, Iterator

import httpx
import pytest

from agentplane.app.testing.go_app import AppProcess
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_process import EnvironmentsAccess, GatewayAccess, app_process
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.controller_site import EnvironmentSite
from agentplane.controlplane.environments.testing.environmentcluster.environment_namespace import EnvironmentNamespace
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.environment_fixtures import environment
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.native_gateway_fixtures import (
    controller_enabled,
    dispatcher as session_dispatcher,
    gateway_service,
    runtime_client as environment_control,
)
from util.net import refusing_tcp_endpoint

__all__ = ["controller_enabled", "environment", "environment_control", "gateway_service", "session_dispatcher"]

# gazelle:include_dep //agentplane/app/testing:app_fixtures
pytest_plugins = ("agentplane.app.testing.app_fixtures",)


@pytest.fixture
def history_writer_namespaces(environment: EnvironmentSite, namespace: EnvironmentNamespace) -> tuple[str, ...]:
    return (environment.namespace, namespace.name, WRITER.namespace)


@pytest.fixture
async def history(history_service: GoHistoryService) -> AsyncIterator[History]:
    async with History(history_service) as history:
        yield history


@pytest.fixture
def event_logs(history: History, namespace: EnvironmentNamespace, environment: EnvironmentCluster) -> SessionHistory:
    return SessionHistory(
        history, environment_namespaces={environment.name: environment.namespace, "live": namespace.name}
    )


@pytest.fixture
def content(history: History) -> SessionHistory:
    return SessionHistory(history)


@pytest.fixture
async def namespace(api_server: KubernetesApiServer, policy_controllers: PolicyControllers) -> EnvironmentNamespace:
    return await EnvironmentNamespace.new(api_server, policy_controllers)


AUDIENCE = "agentplane-test"
_AGENT = "test-agent"


async def _bearer(api_server: KubernetesApiServer, account: ServiceAccountRef) -> dict[str, str]:
    return {"Authorization": f"Bearer {await api_server.workload_token(account, [AUDIENCE])}"}


@pytest.fixture
async def operator_auth(app: AppProcess) -> dict[str, str]:
    assert app.operator_id_token is not None
    return {"Authorization": f"Bearer {app.operator_id_token}"}


@pytest.fixture
async def kubernetes_auth(api_server: KubernetesApiServer, namespace: EnvironmentNamespace) -> dict[str, str]:
    return await _bearer(api_server, namespace.account(_AGENT))


@pytest.fixture
def app_config() -> dict[str, object]:
    return {}


@pytest.fixture
def gateway_access(gateway_service: DispatcherProcess) -> GatewayAccess:
    return GatewayAccess(
        gateway_service.target,
        policy_controller=gateway_service.policy_controller,
        tls=gateway_service.client_tls,
        environment_runtime_ca=gateway_service.environment_service.ca,
    )


@pytest.fixture
async def app(
    db_url: str,
    history_service: GoHistoryService,
    environment: EnvironmentSite,
    gateway_access: GatewayAccess,
    app_config: dict[str, object],
) -> AsyncIterator[AppProcess]:
    async with app_process(
        db_url,
        history_service,
        environments=EnvironmentsAccess(kubeconfig=environment.server.kubeconfig, namespace=environment.namespace),
        gateway=gateway_access,
        config=app_config,
    ) as process:
        yield process


@pytest.fixture
def store(http: httpx.AsyncClient) -> SessionHTTP:
    return SessionHTTP(http)


@pytest.fixture
def refused_address() -> Iterator[str]:
    with refusing_tcp_endpoint() as (host, port):
        yield f"{host}:{port}"
