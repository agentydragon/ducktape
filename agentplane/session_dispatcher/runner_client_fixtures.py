"""Native Runner fixtures used by the Runner client acceptance tests."""

import pytest

from agentplane.app.testing.runtime_fixtures import runner
from agentplane.env.e2e.testing.failure_journal import pytest_runtest_makereport
from agentplane.env.e2e.testing.fixtures import config, endpoint, harness, model, runner_gateway, spec, workspace
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_service,
    service_database_template,
    service_history_db_url,
)
from agentplane.history_service.testing.go_service import WRITER
from agentplane.policy_controller.testing.fixtures import policy_controllers
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.testing.kubernetes_apiserver_fixtures import api_server, kubeconfig
from agentplane.testing.native_gateway_fixtures import (
    controller_enabled,
    dispatcher as session_dispatcher,
    dispatcher_database_url,
    gateway_service,
    runtime_client as sandbox_control,
)
from agentplane.testing.sandbox_fixtures import sandbox
from testing.postgres_fixtures import (
    database_clones,
    database_names,
    postgres_admin_url,
    postgres_container,
    postgres_image,
)

__all__ = [
    "api_server",
    "config",
    "controller_enabled",
    "database_clones",
    "database_names",
    "dispatcher_database_url",
    "endpoint",
    "gateway_service",
    "harness",
    "history_certificate_crd",
    "history_service",
    "history_writer_namespaces",
    "kubeconfig",
    "model",
    "policy_controllers",
    "postgres_admin_url",
    "postgres_container",
    "postgres_image",
    "pytest_runtest_makereport",
    "runner",
    "runner_gateway",
    "sandbox",
    "sandbox_control",
    "service_database_template",
    "service_history_db_url",
    "session_dispatcher",
    "spec",
    "workspace",
]


@pytest.fixture
def history_writer_namespaces(sandbox: SandboxCluster) -> tuple[str, ...]:
    """The Sandbox's runner pushes its journal. Scripted writers push as WRITER."""
    return (sandbox.namespace, WRITER.namespace)
