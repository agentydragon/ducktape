"""The Policy Controller the egress proxy reads Identities from, serving them from its own database.

The proxy reads Identities only through PolicyService, so its tests run the real controller (the Component tier,
docs/test_tiers.md) with `identity_store: database`. A test creates Identities through
`PolicyController.create_identity`, never as `Identity` custom resources. The controller reads the test's API server
with the admin kubeconfig, so a test that cuts a replica's API access leaves the Identity view intact: the Identities
never lived there.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from pathlib import Path

from agentplane.policy_controller.settings import IdentityStore
from agentplane.policy_controller.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from testing.postgres import DatabaseNames, create_temporary_database
from util.db_url import render_postgresql_url


@asynccontextmanager
async def egress_policy_controller(
    api: KubernetesApiServer, namespace: str, directory: Path, *, postgres_admin_url: str, database_names: DatabaseNames
) -> AsyncIterator[PolicyController]:
    """A database-mode Policy Controller over `api`'s `namespace`, with its own temporary database.

    It creates `namespace`. `directory` is created here and holds its certificates and config. The egress proxy
    reads it as `EGRESS_PROXY_URI`.
    """
    async with AsyncExitStack() as stack:
        url = stack.enter_context(create_temporary_database(postgres_admin_url, database_names()))
        controllers = PolicyControllers(
            api.kubeconfig,
            directory,
            stack,
            database_url=render_postgresql_url(url, "postgresql", query={"sslmode": "disable"}),
            identity_store=IdentityStore.DATABASE,
        )
        yield await controllers.serving(namespace)
