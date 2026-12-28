"""Shared fixtures for browser tests backed by the live app and gateway."""

from collections.abc import AsyncIterator, Iterator

import pytest
from playwright.async_api import Page

from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.replication_source import SANDBOX
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import (
    EnvironmentCluster,
    environment_cluster,
)
from agentplane.history_service.testing.browser_postgres import BrowserPostgres
from agentplane.history_service.testing.go_service import WRITER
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
def history_writer_namespaces(sandbox: EnvironmentCluster) -> tuple[str, ...]:
    """Authorize the scripted Environment and the History fixture's own writer."""
    return (sandbox.namespace, WRITER.namespace)


@pytest.fixture
def event_logs(history: History, sandbox: EnvironmentCluster) -> SessionHistory:
    return SessionHistory(history, sandbox_namespaces={sandbox.name: sandbox.namespace})


@pytest.fixture
async def sandbox(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[EnvironmentCluster]:
    """The `ReplicationSource`'s."""
    async with environment_cluster(api_server, policy_controllers, name=SANDBOX) as started:
        yield started
