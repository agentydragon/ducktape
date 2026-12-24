"""Register the real-browser and app integration fixtures every browser suite here uses.

`sandbox` and `service_history_db_url` come from `thread_browser_backends`, not the integration
plugin, so the browser suites' Sandbox is the `ReplicationSource`'s and History's database is a clone
of the shard's template."""

from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from dataclasses import dataclass
from pathlib import Path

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
    page,
    replay_after,
    thread_browser,
    thread_browser_session,
    thread_source,
    viewport,
)
from agentplane.app.testing.thread_browser_backends import review_view, sandbox, service_history_db_url
from agentplane.history_service.testing.electric_service import BrowserPostgres, browser_postgres_server
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_on,
    history_service_fixture,
    service_database_template,
)
from agentplane.policy.testing.fixtures import policy_controllers
from agentplane.testing.kubernetes_apiserver import control_plane
from agentplane.testing.kubernetes_apiserver_fixtures import api_server
from testing.postgres_fixtures import database_clones, database_names

history_service = history_service_fixture(isolate_writer_namespace=True)


@pytest.fixture(scope="session")
def postgres_admin_url(thread_browser_postgres: BrowserPostgres) -> str:
    """Use the shard's logical-WAL PostgreSQL for the separate app and Dispatcher databases."""
    return thread_browser_postgres.admin_url


@dataclass(frozen=True)
class BrowserServices:
    kubeconfig: Path
    postgres: BrowserPostgres


@pytest.fixture(scope="session")
def browser_services() -> Iterator[BrowserServices]:
    """Start the shard's independent servers together, before any case opens its own clients."""
    with ExitStack() as cluster, ExitStack() as database:
        # Join startup before either stack unwinds, including when PostgreSQL setup fails.
        with ThreadPoolExecutor(max_workers=1) as startup:
            config = startup.submit(cluster.enter_context, control_plane())
            postgres = database.enter_context(browser_postgres_server())
            services = BrowserServices(config.result(), postgres)
        yield services


@pytest.fixture(scope="session")
def kubeconfig(browser_services: BrowserServices) -> Path:
    return browser_services.kubeconfig


@pytest.fixture(scope="session")
def thread_browser_postgres(browser_services: BrowserServices) -> BrowserPostgres:
    return browser_services.postgres
