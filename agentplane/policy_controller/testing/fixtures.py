"""The test's Policy Controllers, one per policy namespace of its API server.

Register per module (`pytest_plugins`) next to the fixtures that start launchers taking a `PolicyController`.
"""

from collections.abc import AsyncIterator, Mapping, Set
from contextlib import AbstractAsyncContextManager, AsyncExitStack, asynccontextmanager
from pathlib import Path

import pytest

from agentplane.environments.testing.environment_service_endpoint import EnvironmentServiceEndpoint
from agentplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.net.peertls.config import SANDBOX_CONTROLLER_URI, ServiceSPIFFEID
from agentplane.policy_controller.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from testing.postgres import DatabaseNames, create_temporary_database
from util.db_url import render_postgresql_url


@pytest.fixture
async def policy_controllers(
    api_server: KubernetesApiServer, tmp_path: Path, postgres_admin_url: str, database_names: DatabaseNames
) -> AsyncIterator[PolicyControllers]:
    """PostgreSQL-backed controllers: every Identity in the suite is created through PolicyService.

    Needs the suite's `postgres_admin_url` and `database_names` fixtures: each controller migrates the test's own database.
    """
    async with run_policy_controllers(api_server, tmp_path, postgres_admin_url, database_names) as controllers:
        yield controllers


@asynccontextmanager
async def run_policy_controllers(
    api_server: KubernetesApiServer,
    directory: Path,
    postgres_admin_url: str,
    database_names: DatabaseNames,
    *,
    workload_readers: frozenset[ServiceSPIFFEID] = frozenset(),
    workload_reader_namespaces: Mapping[ServiceSPIFFEID, Set[str]] | None = None,
) -> AsyncIterator[PolicyControllers]:
    """Start namespace-local fixtures, each with its namespace's EnvironmentService over the test's one Environments
    database. Workload readers require the Certificate CRD on the fixture API server."""
    async with AsyncExitStack() as stack:
        url = stack.enter_context(create_temporary_database(postgres_admin_url, database_names()))
        environments_url = stack.enter_context(create_temporary_database(postgres_admin_url, database_names()))

        def environments(
            controller: PolicyController, endpoint: EnvironmentServiceEndpoint
        ) -> AbstractAsyncContextManager[EnvironmentServiceProcess]:
            # Only the controller reads it; it dials no Runtime.
            return run_environment_service(
                api_server.kubeconfig,
                controller,
                caller_uri=SANDBOX_CONTROLLER_URI,
                endpoint=endpoint,
                runtime_proxy=False,
            )

        yield PolicyControllers(
            api_server.kubeconfig,
            directory,
            stack,
            database_url=render_postgresql_url(url, "postgresql", query={"sslmode": "disable"}),
            environments_database_url=environments_url,
            environments=environments,
            workload_readers=workload_readers,
            workload_reader_namespaces=workload_reader_namespaces,
        )
