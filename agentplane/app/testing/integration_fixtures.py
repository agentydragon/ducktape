"""Pytest plugin for the app integration suite's real service fixtures."""

import subprocess
from collections.abc import AsyncIterator, Iterator

import httpx
import pytest
from python.runfiles import Runfiles
from sqlalchemy.ext.asyncio import AsyncEngine, create_async_engine

from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_process import AppProcess, GatewayAccess, SandboxesAccess, app_process
from agentplane.app.testing.thread_test_support import ThreadHTTP
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_on,
    history_policy_controllers as policy_controllers,
    history_service,
    service_database_template,
    service_history_db_url,
)
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.sandboxes.testing.sandbox_namespace import SandboxNamespace
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.electric_role import ensure_electric_role
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.kubernetes_apiserver_fixtures import api_server, kubeconfig
from agentplane.testing.native_gateway_fixtures import (
    controller_enabled,
    dispatcher as session_dispatcher,
    dispatcher_database_url,
    gateway_service,
    runtime_client as sandbox_control,
)
from agentplane.testing.sandbox_fixtures import sandbox
from testing.postgres import DatabaseClones, PostgresDatabaseTemplate
from testing.postgres_fixtures import (
    database_clones,
    database_names,
    postgres_admin_url,
    postgres_container,
    postgres_image,
)
from testing.sqlalchemy_engines import managed_async_engine
from util.db_url import render_postgresql_url
from util.net import refusing_tcp_endpoint

# These imported fixtures and the hook are part of this plugin's public pytest surface.
__all__ = [
    "api_server",
    "controller_enabled",
    "database_clones",
    "database_names",
    "dispatcher_database_url",
    "gateway_service",
    "history_certificate_crd",
    "history_on",
    "history_service",
    "kubeconfig",
    "policy_controllers",
    "postgres_admin_url",
    "postgres_container",
    "postgres_image",
    "sandbox",
    "sandbox_control",
    "service_database_template",
    "service_history_db_url",
    "session_dispatcher",
]

# gazelle:include_dep @pypi//psycopg
# gazelle:include_dep @pypi//asyncpg
# gazelle:include_dep @pypi//protobuf


@pytest.fixture(scope="session")
def app_database_template(postgres_admin_url: str) -> Iterator[PostgresDatabaseTemplate]:
    ensure_electric_role(postgres_admin_url)
    with PostgresDatabaseTemplate(postgres_admin_url, "agentplane_app_test_template") as template:
        migrated = subprocess.run(
            [
                (Runfiles.CreateOrRaise().root() / "ducktape/agentplane/app/cmd/agentplane-app_/agentplane-app"),
                "--migrate-only",
            ],
            env={
                "AGENTPLANE_DATABASE_URL": render_postgresql_url(
                    template.url, "postgresql", query={"sslmode": "disable"}
                )
            },
            capture_output=True,
            text=True,
            check=False,
            timeout=60,
        )
        assert migrated.returncode == 0, migrated.stdout + migrated.stderr
        yield template


@pytest.fixture
def db_url(app_database_template: PostgresDatabaseTemplate, database_clones: DatabaseClones) -> str:
    return database_clones.clone(app_database_template, drivername="postgresql+asyncpg")


@pytest.fixture
async def engine(db_url: str) -> AsyncIterator[AsyncEngine]:
    async with managed_async_engine(create_async_engine(db_url)) as engine:
        yield engine


@pytest.fixture
def history_writer_namespaces(sandbox: SandboxCluster, namespace: SandboxNamespace) -> tuple[str, ...]:
    return (sandbox.namespace, namespace.name, WRITER.namespace)


@pytest.fixture
async def history(history_service: GoHistoryService) -> AsyncIterator[History]:
    async with History(history_service) as history:
        yield history


@pytest.fixture
def event_logs(history: History, namespace: SandboxNamespace, sandbox: SandboxCluster) -> SessionHistory:
    return SessionHistory(history, sandbox_namespaces={sandbox.name: sandbox.namespace, "live": namespace.name})


@pytest.fixture
def content(history: History) -> SessionHistory:
    return SessionHistory(history)


@pytest.fixture
async def namespace(api_server: KubernetesApiServer, policy_controllers: PolicyControllers) -> SandboxNamespace:
    created = await SandboxNamespace.new(api_server, policy_controllers.sandbox_records)
    # History registers the namespace's runners through the controller whose EnvironmentService serves their rows.
    await policy_controllers.serving(created.name, workload_registrations=True)
    return created


AUDIENCE = "agentplane-test"
_AGENT = "test-agent"


async def _bearer(api_server: KubernetesApiServer, account: ServiceAccountRef) -> dict[str, str]:
    return {"Authorization": f"Bearer {await api_server.workload_token(account, [AUDIENCE])}"}


@pytest.fixture
async def operator_auth(app: AppProcess) -> dict[str, str]:
    assert app.operator_id_token is not None
    return {"Authorization": f"Bearer {app.operator_id_token}"}


@pytest.fixture
async def kubernetes_auth(api_server: KubernetesApiServer, namespace: SandboxNamespace) -> dict[str, str]:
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
    sandbox: SandboxCluster,
    gateway_access: GatewayAccess,
    app_config: dict[str, object],
) -> AsyncIterator[AppProcess]:
    async with app_process(
        db_url,
        history_service,
        sandboxes=SandboxesAccess(kubeconfig=sandbox.server.kubeconfig, namespace=sandbox.namespace),
        gateway=gateway_access,
        config=app_config,
    ) as process:
        yield process


@pytest.fixture
async def http(app: AppProcess) -> AsyncIterator[httpx.AsyncClient]:
    async with httpx.AsyncClient(
        base_url=app.url, cookies=app.cookies, headers={"Origin": app.url}, timeout=60
    ) as client:
        yield client


@pytest.fixture
def store(http: httpx.AsyncClient) -> ThreadHTTP:
    return ThreadHTTP(http)


@pytest.fixture
def refused_address() -> Iterator[str]:
    with refusing_tcp_endpoint() as (host, port):
        yield f"{host}:{port}"
