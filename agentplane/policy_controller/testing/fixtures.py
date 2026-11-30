"""The test's Policy Controllers, one per policy namespace of its API server.

Register per module (`pytest_plugins`) next to the fixtures that start launchers taking a `PolicyController`.
"""

from collections.abc import AsyncIterator
from contextlib import AsyncExitStack
from pathlib import Path

import pytest

from agentplane.policy_controller.settings import IdentityStore
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from testing.postgres import DatabaseNames, create_temporary_database
from util.db_url import render_postgresql_url


@pytest.fixture
async def policy_controllers(
    api_server: KubernetesApiServer, tmp_path: Path, postgres_admin_url: str, database_names: DatabaseNames
) -> AsyncIterator[PolicyControllers]:
    """Controllers with `identity_store: database`: every Identity in the suite is created through PolicyService.

    Needs the suite's `postgres_admin_url` and `database_names` fixtures: each controller migrates the test's own database.
    """
    async with AsyncExitStack() as stack:
        url = stack.enter_context(create_temporary_database(postgres_admin_url, database_names()))
        yield PolicyControllers(
            api_server.kubeconfig,
            tmp_path,
            stack,
            database_url=render_postgresql_url(url, "postgresql", query={"sslmode": "disable"}),
            identity_store=IdentityStore.DATABASE,
        )
