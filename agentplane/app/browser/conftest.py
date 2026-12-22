"""Register the real-browser and app integration fixtures every browser suite here uses.

`sandbox` and `service_history_db_url` come from `thread_browser_backends`, not the integration
plugin, so the browser suites' Sandbox is the `ReplicationSource`'s and History reads Electric's
database."""

import pytest

from agentplane.app.testing.integration_fixtures import (
    app,
    app_config,
    app_database_template,
    content,
    controller_enabled,
    db_url,
    engine,
    event_logs,
    gateway_access,
    gateway_service,
    history,
    history_writer_namespaces,
    http,
    kubernetes_auth,
    namespace,
    operator_auth,
    refused_address,
    sandbox_control,
    session_dispatcher,
    store,
)
from agentplane.app.testing.thread_browser import (
    browser_app,
    certificate,
    electric,
    page,
    replay_after,
    thread_browser,
    thread_browser_postgres,
    thread_browser_session,
    thread_source,
    viewport,
)
from agentplane.app.testing.thread_browser_backends import review_view, sandbox, service_history_db_url
from agentplane.history_service.testing.electric_service import BrowserPostgres
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_on,
    history_service_fixture,
    service_database_template,
)
from agentplane.policy.testing.fixtures import policy_controllers
from agentplane.testing.kubernetes_apiserver_fixtures import api_server, kubeconfig
from testing.postgres_fixtures import database_clones, database_names

history_service = history_service_fixture(isolate_writer_namespace=True)


@pytest.fixture(scope="session")
def postgres_admin_url(thread_browser_postgres: BrowserPostgres) -> str:
    """Use the shard's logical-WAL PostgreSQL for the separate app and Dispatcher databases."""
    return thread_browser_postgres.admin_url
