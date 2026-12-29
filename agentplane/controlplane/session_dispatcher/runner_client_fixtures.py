"""Native Runner fixtures used by the Runner client acceptance tests."""

from agentplane.env.e2e.testing.fixtures import history_writer_namespaces
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_service,
    service_database_template,
    service_history_db_url,
)
from agentplane.policy.testing.fixtures import policy_controllers
from agentplane.testing.environment_fixtures import environment
from agentplane.testing.kubernetes_apiserver_fixtures import api_server, kubeconfig
from agentplane.testing.native_gateway_fixtures import (
    controller_enabled,
    dispatcher as session_dispatcher,
    gateway_service,
    runtime_client as environment_control,
)
from agentplane.testing.runtime_fixtures import (
    config,
    endpoint,
    harness,
    model,
    pytest_runtest_makereport,
    runner,
    runner_gateway,
    spec,
    workspace,
)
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
    "endpoint",
    "environment",
    "environment_control",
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
    "service_database_template",
    "service_history_db_url",
    "session_dispatcher",
    "spec",
    "workspace",
]
