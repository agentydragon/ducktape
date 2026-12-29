"""History fixtures for App suites with a single Environment as writer."""

import pytest

from agentplane.app.testing.history import SessionHistory
from agentplane.controlplane.environments.testing.controller_site import EnvironmentSite
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.history_service.testing.history import History
from agentplane.net.peertls.config import HISTORY_SERVICE_URI

# Authorize History when the Environment starts its controller, before History connects.
policy_controllers = workload_policy_controllers(HISTORY_SERVICE_URI)


@pytest.fixture
def history_writer_namespaces(environment: EnvironmentSite) -> tuple[str, ...]:
    """Only the Environment under test writes to History."""
    return (environment.namespace,)


@pytest.fixture
def event_logs(history: History, environment: EnvironmentCluster) -> SessionHistory:
    return SessionHistory(history, environment_namespaces={environment.name: environment.namespace})
