"""Production service composition without the app or an in-test Kubernetes cluster."""

from collections.abc import Awaitable, Callable

import pytest

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    create_and_wait,
)
from agentplane.env.e2e.testing.process_fixtures import RunnerProcess
from agentplane.proto import session_pb2
from agentplane.testing.environment_fixtures import environment
from agentplane.testing.native_service_fixtures import (
    api_server,
    config,
    control,
    controller_enabled,
    database_clones,
    database_names,
    dispatcher,
    endpoint,
    gateway_service,
    history_certificate_crd,
    history_service,
    ingress,
    kubeconfig,
    model,
    policy_controllers,
    postgres_admin_url,
    postgres_container,
    postgres_image,
    runtime_binary,
    runtime_client,
    service_database_template,
    service_history_db_url,
    spec,
    start_runtime,
    workspace,
)

# gazelle:include_dep @pypi//protobuf


@pytest.fixture
def harness() -> session_pb2.Harness:
    return session_pb2.HARNESS_CLAUDE


@pytest.fixture
async def started_session(
    dispatcher: SessionDispatcherClient,
    environment: EnvironmentCluster,
    spec: session_pb2.SessionSpec,
    start_runtime: Callable[[], Awaitable[RunnerProcess]],
) -> tuple[RunnerProcess, str]:
    """Start the standard Runtime and create one Session in the native contract stack."""
    process = await start_runtime()
    session_id = await create_and_wait(dispatcher, spec, environment.execution_identity)
    return process, session_id
