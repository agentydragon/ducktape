"""Real App, database and History fixtures shared by tests with local and full service peers."""

import subprocess
from collections.abc import AsyncIterator, Iterator

import httpx
import pytest
from python.runfiles import Runfiles
from sqlalchemy.ext.asyncio import AsyncEngine, create_async_engine

from agentplane.app.testing.replication_process import AppProcess
from agentplane.history_service.testing.fixtures import (
    history_certificate_crd,
    history_on,
    history_policy_controllers as policy_controllers,
    history_service,
    service_database_template,
    service_history_db_url,
)
from agentplane.testing.electric_role import ensure_electric_role
from agentplane.testing.kubernetes_apiserver_fixtures import api_server, kubeconfig
from agentplane.testing.postgres_url import go_postgres_url
from testing.postgres import DatabaseClones, PostgresDatabaseTemplate
from testing.postgres_fixtures import (
    database_clones,
    database_names,
    empty_postgres_url,
    postgres_admin_url,
    postgres_container,
    postgres_image,
)
from testing.sqlalchemy_engines import managed_async_engine

__all__ = [
    "api_server",
    "database_clones",
    "database_names",
    "empty_postgres_url",
    "history_certificate_crd",
    "history_on",
    "history_service",
    "kubeconfig",
    "policy_controllers",
    "postgres_admin_url",
    "postgres_container",
    "postgres_image",
    "service_database_template",
    "service_history_db_url",
]

# gazelle:include_dep @pypi//psycopg
# gazelle:include_dep @pypi//asyncpg
# gazelle:include_dep @pypi//protobuf


@pytest.fixture(scope="session")
def app_database_template(postgres_admin_url: str) -> Iterator[PostgresDatabaseTemplate]:
    ensure_electric_role(postgres_admin_url)
    with PostgresDatabaseTemplate(postgres_admin_url, "agentplane_app_test_template") as template:
        migrated = subprocess.run(
            [
                (Runfiles.CreateOrRaise().root() / "ducktape/agentplane/app/cmd/agentplane-app_/agentplane-app"),
                "--migrate-only",
            ],
            env={"AGENTPLANE_DATABASE_URL": go_postgres_url(template.url)},
            capture_output=True,
            text=True,
            check=False,
            timeout=60,
        )
        assert migrated.returncode == 0, migrated.stdout + migrated.stderr
        yield template


@pytest.fixture
def db_url(app_database_template: PostgresDatabaseTemplate, database_clones: DatabaseClones) -> str:
    return database_clones.clone(app_database_template, drivername="postgresql+asyncpg")


@pytest.fixture
async def engine(db_url: str) -> AsyncIterator[AsyncEngine]:
    async with managed_async_engine(create_async_engine(db_url)) as engine:
        yield engine


@pytest.fixture
async def http(app: AppProcess) -> AsyncIterator[httpx.AsyncClient]:
    async with httpx.AsyncClient(
        base_url=app.url, cookies=app.cookies, headers={"Origin": app.url}, timeout=60
    ) as client:
        yield client
