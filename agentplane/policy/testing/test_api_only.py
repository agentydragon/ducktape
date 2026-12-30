"""Exercise the production PolicyService binary using PostgreSQL and mTLS alone."""

from collections.abc import AsyncIterator
from pathlib import Path

import pytest
import pytest_bazel

from agentplane.net.peertls.config import EGRESS_PROXY_URI
from agentplane.policy.testing.policy_controller_process import WRITER_URI, PolicyController, policy_controller
from agentplane.testing.postgres_url import go_postgres_url

# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = ["testing.postgres_fixtures"]


@pytest.fixture
async def catalog(tmp_path: Path, empty_postgres_url: str) -> AsyncIterator[PolicyController]:
    async with policy_controller(
        None,
        policy_namespace="catalog",
        directory=tmp_path / "policy-service",
        client_uris={WRITER_URI, EGRESS_PROXY_URI},
        writer_uris=frozenset({WRITER_URI}),
        database_url=go_postgres_url(empty_postgres_url),
    ) as controller:
        yield controller


async def test_replacement_serves_records_after_the_controller_exits(catalog: PolicyController) -> None:
    """A controller that exits, as one does after losing its Lease, is replaced on the listener its clients dial."""
    identity = await catalog.create_identity("test-restart-survivor", "API-only test identity")
    await catalog.process.current.kill()
    # The listener stays open across generations: this call waits in its backlog for the replacement.
    assert await catalog.get_identity(identity.identity.name) == identity


if __name__ == "__main__":
    pytest_bazel.main()
