"""Shared fixtures for browser tests backed by the live app and gateway."""

from collections.abc import AsyncIterator, Iterator

import pytest
from playwright.async_api import Page

from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_source import ENVIRONMENT
from agentplane.controlplane.environments.testing.controller_site import EnvironmentSite
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import (
    EnvironmentCluster,
    environment_cluster,
)
from agentplane.history_service.testing.browser_postgres import BrowserPostgres
from agentplane.history_service.testing.history import History
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from devinfra.testing.output_writer import BoundTestOutputs
from testing.frontend_visual.capture import VisualPage
from testing.postgres import DatabaseClones


@pytest.fixture
def review_view(page: Page, test_outputs: BoundTestOutputs) -> Iterator[VisualPage]:
    with VisualPage(page, outputs=test_outputs, title="Agentplane Session browser") as view:
        yield view


@pytest.fixture
def service_history_db_url(session_browser_postgres: BrowserPostgres, database_clones: DatabaseClones) -> str:
    """A clone of the shard's migrated History database."""
    return database_clones.clone(session_browser_postgres.template, drivername="postgresql+asyncpg")


@pytest.fixture
def history_writer_namespaces(environment: EnvironmentSite) -> tuple[str, ...]:
    """The scripted Runner writes in the Environment namespace unique to this case."""
    return (environment.namespace,)


@pytest.fixture
def event_logs(history: History, environment: EnvironmentCluster) -> SessionHistory:
    return SessionHistory(history, environment_namespaces={environment.name: environment.namespace})


@pytest.fixture
async def environment(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[EnvironmentCluster]:
    """The `ReplicationSource`'s."""
    async with environment_cluster(api_server, policy_controllers, name=ENVIRONMENT) as started:
        yield started
