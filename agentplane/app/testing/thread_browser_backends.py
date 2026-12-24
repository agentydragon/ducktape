"""Shared fixtures for browser tests backed by the live app and gateway."""

from collections.abc import AsyncIterator, Iterator

import pytest
from playwright.async_api import Page

from agentplane.app.testing.replication_source import SANDBOX
from agentplane.controlplane.environments.testing.sandboxcluster.kubernetes import SandboxCluster, sandbox_cluster
from agentplane.history_service.testing.electric_service import BrowserPostgres
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from devinfra.testing.output_writer import BoundTestOutputs
from testing.frontend_visual.capture import VisualPage
from testing.postgres import DatabaseClones


@pytest.fixture
def review_view(page: Page, test_outputs: BoundTestOutputs) -> Iterator[VisualPage]:
    with VisualPage(page, outputs=test_outputs, title="Agentplane Thread browser") as view:
        yield view


@pytest.fixture
def service_history_db_url(thread_browser_postgres: BrowserPostgres, database_clones: DatabaseClones) -> str:
    """A clone of the shard's migrated History database."""
    return database_clones.clone(thread_browser_postgres.template, drivername="postgresql+asyncpg")


@pytest.fixture
async def sandbox(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[SandboxCluster]:
    """The `ReplicationSource`'s."""
    async with sandbox_cluster(api_server, policy_controllers, name=SANDBOX) as started:
        yield started
