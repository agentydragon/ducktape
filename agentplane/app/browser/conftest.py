"""Register the browser suites' real App, scripted Environment, and shard-local services."""

import gc
from collections.abc import Iterator
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from dataclasses import dataclass
from pathlib import Path

import pytest

from agentplane.app.testing.app_fixtures import app_database_template, db_url, engine, http
from agentplane.app.testing.browser_frontend_fixtures import browser_frontend
from agentplane.app.testing.environment_history_fixtures import (
    event_logs,
    history_writer_namespaces,
    policy_controllers,
)
from agentplane.app.testing.integration_fixtures import (
    app,
    app_config,
    content,
    controller_enabled,
    environment_control,
    gateway_access,
    gateway_service,
    history,
    kubernetes_auth,
    namespace,
    operator_auth,
    refused_address,
    session_dispatcher,
    store,
)
from agentplane.app.testing.session_browser import (
    browser_app,
    certificate,
    open_session_browser,
    page,
    session_browser,
    session_source,
    viewport,
)
from agentplane.app.testing.session_browser_backends import environment, review_view, service_history_db_url
from agentplane.history_service.testing.browser_postgres import BrowserPostgres, browser_postgres_server
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_on,
    history_service,
    service_database_template,
)
from agentplane.testing.kubernetes_apiserver import control_plane
from agentplane.testing.kubernetes_apiserver_fixtures import api_server
from testing.postgres_fixtures import database_clones, database_names


def pytest_collection_finish() -> None:
    """Keep full garbage collections from rescanning every imported module.

    The browser's proxy serves on the test's event loop, so a collection stalls every request the page has out.
    """
    gc.collect()
    gc.freeze()


@pytest.fixture(scope="session")
def postgres_admin_url(session_browser_postgres: BrowserPostgres) -> str:
    """Use the shard's PostgreSQL for the separate app and Dispatcher databases."""
    return session_browser_postgres.admin_url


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
def session_browser_postgres(browser_services: BrowserServices) -> BrowserPostgres:
    return browser_services.postgres
