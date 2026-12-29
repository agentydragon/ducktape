"""Live egress checks against the Kubernetes API."""

from __future__ import annotations

import pytest
import pytest_bazel

# gazelle:include_dep @pypi//protobuf
from agentplane.app.testing.client import Client
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.scenarios import egress

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep //agentplane/system_tests:app_fixtures
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin", "agentplane.system_tests.app_fixtures")


@pytest.mark.real_model
async def test_a_bound_environment_reaches_what_its_policy_names_and_nothing_else(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    environments: Environments,
    harness: session_pb2.Harness,
    model: str,
) -> None:
    await egress.a_bound_environment_reaches_what_its_policy_names_and_nothing_else(
        cluster, client, dispatcher, environments, harness, model
    )


if __name__ == "__main__":
    pytest_bazel.main()
