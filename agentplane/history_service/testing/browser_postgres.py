"""A shard-local PostgreSQL server with a migrated History template, for browser tests."""

from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass

from sqlalchemy import URL

# SQLAlchemy loads the driver selected by the URL scheme at runtime.
# gazelle:include_dep @pypi//psycopg
from agentplane.history_service.testing.go_service import migrated_history_template
from agentplane.testing.electric_role import ensure_electric_role
from testing.postgres import PostgresDatabaseTemplate
from testing.postgres_fixtures import start_postgres_container


@dataclass(frozen=True)
class BrowserPostgres:
    """Shard-local PostgreSQL server and migrated template for isolated browser cases."""

    admin_url: str
    template: PostgresDatabaseTemplate


@contextmanager
def browser_postgres_server() -> Iterator[BrowserPostgres]:
    """Start one PostgreSQL server and migrate its clone template once per shard."""
    container = start_postgres_container()
    try:
        admin_url = URL.create(
            "postgresql+psycopg",
            username=container.username,
            password=container.password,
            host=container.get_container_host_ip(),
            port=int(container.get_exposed_port(container.port)),
            database=container.dbname,
        ).render_as_string(hide_password=False)
        ensure_electric_role(admin_url)
        with migrated_history_template(admin_url, "agentplane_browser_history_template") as template:
            yield BrowserPostgres(admin_url, template)
    finally:
        container.stop()
