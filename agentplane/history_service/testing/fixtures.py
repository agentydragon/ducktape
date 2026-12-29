"""Fixtures for tests that read or write through the built Go History Service.

They authenticate through `api_server` (`agentplane/testing/kubernetes_apiserver_fixtures.py`), which the
importing conftest imports beside them with `policy_controllers`, and resolve Identities through the Policy Controller for the
default writer's namespace.
"""

from collections.abc import AsyncIterator, Callable, Iterator, Mapping, Sequence, Set
from contextlib import AbstractAsyncContextManager
from pathlib import Path

import pytest
import pytest_asyncio
from _pytest.fixtures import FixtureFunctionDefinition

from agentplane.history_service.testing.go_service import (
    WRITER,
    GoHistoryService,
    go_history_service,
    migrated_history_template,
)
from agentplane.history_service.testing.history import History, scripted_history
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.policy.testing.fixtures import run_policy_controllers
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.certificate_crd import install_certificate_crd
from agentplane.testing.electric_role import ensure_electric_role
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from testing.postgres import DatabaseClones, DatabaseNames, PostgresDatabaseTemplate


@pytest_asyncio.fixture(scope="session", loop_scope="session")
async def history_certificate_crd(kubeconfig: Path) -> None:
    """Install the Certificate CRD needed when a fixture Policy Controller issues a History workload SVID."""
    await install_certificate_crd(kubeconfig)


def workload_policy_controllers(
    *readers: str, namespaces: Mapping[str, Set[str]] | None = None
) -> FixtureFunctionDefinition:
    """Start controllers after Certificate CRD installation, with only the suite's workload readers."""

    @pytest.fixture(name="policy_controllers")
    async def controllers(
        api_server: KubernetesApiServer,
        tmp_path: Path,
        postgres_admin_url: str,
        database_names: DatabaseNames,
        history_certificate_crd: None,
    ) -> AsyncIterator[PolicyControllers]:
        async with run_policy_controllers(
            api_server,
            tmp_path,
            postgres_admin_url,
            database_names,
            workload_readers=frozenset(readers),
            workload_reader_namespaces=namespaces,
        ) as running:
            yield running

    return controllers


history_policy_controllers = workload_policy_controllers(
    HISTORY_SERVICE_URI, namespaces={HISTORY_SERVICE_URI: {WRITER.namespace}}
)


@pytest.fixture(scope="session")
def service_database_template(postgres_admin_url: str) -> Iterator[PostgresDatabaseTemplate]:
    """The History schema as the Go migrator builds it, once."""
    ensure_electric_role(postgres_admin_url)
    with migrated_history_template(postgres_admin_url, "service_test_template") as template:
        yield template


@pytest.fixture
def service_history_db_url(service_database_template: PostgresDatabaseTemplate, database_clones: DatabaseClones) -> str:
    """The database the History Service runs on; a module whose database is elsewhere overrides it."""
    return database_clones.clone(service_database_template, drivername="postgresql+asyncpg")


@pytest.fixture
def history_writer_namespaces() -> Sequence[str]:
    """The namespaces whose ServiceAccounts may push to the ingress."""
    return (WRITER.namespace,)


@pytest.fixture
async def history_service(
    service_history_db_url: str,
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    history_writer_namespaces: Sequence[str],
    history_certificate_crd: None,
    tmp_path: Path,
) -> AsyncIterator[GoHistoryService]:
    """Use the only authorized namespace for a single-namespace suite, or WRITER for a multi-namespace suite."""
    writer = WRITER
    if WRITER.namespace not in history_writer_namespaces:
        (namespace,) = history_writer_namespaces
        writer = ServiceAccountRef(namespace=namespace, name=WRITER.name)
    async with go_history_service(
        service_history_db_url,
        api=api_server,
        policy_controller=await policy_controllers.serving(
            writer.namespace,
            workload_readers=frozenset({HISTORY_SERVICE_URI}),
            workload_reader_namespaces={HISTORY_SERVICE_URI: set(history_writer_namespaces)},
        ),
        policy_controllers=policy_controllers,
        directory=tmp_path,
        writer_namespaces=history_writer_namespaces,
        default_writer=writer,
    ) as running:
        yield running


@pytest.fixture
def history_on(
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    history_certificate_crd: None,
    tmp_path: Path,
) -> Callable[[str], AbstractAsyncContextManager[History]]:
    """The Go History Service and a scripted `History` on a database other than the default one."""

    def start(database_url: str) -> AbstractAsyncContextManager[History]:
        return scripted_history(database_url, api=api_server, policy_controllers=policy_controllers, directory=tmp_path)

    return start
