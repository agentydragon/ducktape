"""Shared Postgres testcontainer helper + session fixture.

``postgres_container`` and ``postgres_image`` are the shared session fixtures — packages
pull both into their conftest with a bare import (no alias — pytest registers the fixture
by the dict key, so an alias would register under the wrong name; and no ``# noqa`` needed
in conftests, where F401 is ignored). Override ``postgres_image`` in a suite that needs a
non-default image.
``start_postgres_container`` is the underlying preload+start helper for packages that
need to wrap the shared container lifecycle.

``load_oci_image`` checks the image digest and skips loading on a warm worker.

The shared ``postgres_admin_url`` uses the sync psycopg driver. Tests that need asyncpg
should change the driver explicitly on their per-test database URL. Suites that need a
different PostgreSQL image can override ``postgres_image`` in their conftest.
"""

import contextlib
import logging
import re
import time
from collections.abc import AsyncIterator, Generator, Iterator

import pytest
from _pytest.fixtures import FixtureFunctionDefinition
from opentelemetry import trace
from sqlalchemy import Engine, create_engine
from sqlalchemy.engine import URL
from sqlalchemy.ext.asyncio import AsyncEngine
from testcontainers.community.postgres import PostgresContainer

from devinfra.oci.oci import load_oci_image
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.postgres import (
    DatabaseClones,
    DatabaseNames,
    PostgresDatabaseTemplate,
    create_temporary_database,
    database_name_for_test,
    migrated_database_template,
)
from testing.ryuk import load_ryuk_image
from testing.sqlalchemy_engines import postgres_async_engine
from third_party.containers import postgres_18
from util.db_migrations import MigrationRunner

# SQLAlchemy loads the psycopg dialect from the URL scheme at runtime.
# gazelle:include_dep @pypi//psycopg

logger = logging.getLogger(__name__)
tracer = trace.get_tracer(__name__)


@contextlib.contextmanager
def _onto_disk() -> Iterator[None]:
    """Mirror this module's and `devinfra.oci.oci`'s progress into an undeclared output, as it happens.

    `logger.info` on its own does not survive the one case these lines exist for. pytest buffers
    captured output and a Bazel timeout kills the process, so the account of where the time went
    dies with the buffer — which is why the log of a wedged target is empty rather than damning. A
    file handler flushes per record, so whatever was written before the kill is still on disk and
    still uploaded.
    """
    handler = logging.FileHandler(undeclared_outputs_dir() / "container_setup.log")
    handler.setFormatter(logging.Formatter("%(asctime)s %(name)s %(message)s"))
    watched = [logging.getLogger("devinfra.oci.oci"), logger]
    levels = [each.level for each in watched]
    for each in watched:
        each.addHandler(handler)
        each.setLevel(logging.INFO)
    try:
        yield
    finally:
        for each, level in zip(watched, levels, strict=True):
            each.removeHandler(handler)
            each.setLevel(level)
        handler.close()


def start_postgres_container(image: str = postgres_18.LAYOUT_RLOCATION) -> PostgresContainer:
    """Preload Ryuk + the Postgres image (skipping any the daemon already has), then start it.

    `image` selects a different Postgres build — e.g. `PGVECTOR_PG18` for packages whose schema
    needs the `vector` extension, which the stock image does not ship.

    `container_setup.log` records image-lock wait, load, and container-start timings. This runs
    before pytest emits output, so the setup log locates a timeout that an empty test log cannot
    (<../../devinfra/buildbuddy/debug/2026_08_14_docker_test_timeouts.md>). Image loads are
    serialized per reference; the daemon's container start remains unbounded.
    """
    with _onto_disk():
        load_ryuk_image()
        image_ref = load_oci_image(image)
        container = PostgresContainer(image=image_ref, username="postgres", password="postgres", dbname="postgres")
        started = time.monotonic()
        logger.info("Starting %s", image_ref)
        container.start()
        logger.info("Postgres ready in %.1fs", time.monotonic() - started)
        return container


def dump_schema_for_migration_check(container: PostgresContainer, database: str) -> str:
    """Dump schema for repeat-upgrade comparisons, ignoring the Alembic stamp."""
    result = container.get_wrapped_container().exec_run(
        [
            "pg_dump",
            "-U",
            container.username,
            "--schema-only",
            "--no-owner",
            "--exclude-table=public.alembic_version",
            database,
        ]
    )
    output = result.output.decode()
    assert result.exit_code == 0, output
    # Random psql restriction keys are transport framing, not schema.
    return re.sub(r"^\\(?:un)?restrict .*\n", "", output, flags=re.MULTILINE)


@pytest.fixture(scope="session")
def postgres_image() -> str:
    """Default PostgreSQL image; suites can override this fixture for extensions or settings."""
    return postgres_18.LAYOUT_RLOCATION


@pytest.fixture(scope="session")
def postgres_container(postgres_image: str) -> Generator[PostgresContainer]:
    with tracer.start_as_current_span("postgres_container fixture"):
        container = start_postgres_container(postgres_image)
    try:
        yield container
    finally:
        container.stop()


@pytest.fixture(scope="session")
def postgres_admin_url(postgres_container: PostgresContainer) -> str:
    """Build the sync psycopg admin URL for the shared Postgres container."""
    return URL.create(
        "postgresql+psycopg",
        username=postgres_container.username,
        password=postgres_container.password,
        host=postgres_container.get_container_host_ip(),
        port=int(postgres_container.get_exposed_port(postgres_container.port)),
        database=postgres_container.dbname,
    ).render_as_string(hide_password=False)


@pytest.fixture
def database_names(request: pytest.FixtureRequest) -> DatabaseNames:
    """Allocate safe unique PostgreSQL names scoped to the current pytest node."""
    return DatabaseNames(request.node.nodeid)


@pytest.fixture
def empty_postgres_url(postgres_admin_url: str, database_names: DatabaseNames) -> Iterator[str]:
    """Create a fresh database for a test that applies its own migrations."""
    with create_temporary_database(postgres_admin_url, database_names) as url:
        yield url


@pytest.fixture
def empty_postgres_engine(empty_postgres_url: str) -> Iterator[Engine]:
    """Dispose the sync engine before dropping its initially empty database."""
    engine = create_engine(empty_postgres_url)
    try:
        yield engine
    finally:
        engine.dispose()


@pytest.fixture
def database_clones(database_names: DatabaseNames) -> Iterator[DatabaseClones]:
    """Own template clones for one test and drop them after dependent fixtures finish."""
    with DatabaseClones(database_names) as clones:
        yield clones


def migrated_database_fixtures(
    runner: MigrationRunner, *, drivername: str, template_name: str = "database_template", url_name: str = "db_url"
) -> tuple[FixtureFunctionDefinition, FixtureFunctionDefinition]:
    """Declare a session migration template and a function-scoped clone URL fixture.

    Bind both returned fixtures in the suite's conftest. Explicit names let suites compose
    several databases without the URL fixture resolving a different service's template.
    """

    @pytest.fixture(scope="session", name=template_name)
    def template(postgres_admin_url: str) -> Iterator[PostgresDatabaseTemplate]:
        with migrated_database_template(postgres_admin_url, database_name_for_test(template_name), runner) as migrated:
            yield migrated

    @pytest.fixture(name=url_name)
    def url(request: pytest.FixtureRequest, database_clones: DatabaseClones) -> str:
        source = request.getfixturevalue(template_name)
        return database_clones.clone(source, drivername=drivername)

    return template, url


@pytest.fixture
async def engine(db_url: str) -> AsyncIterator[AsyncEngine]:
    """Own a default asyncpg engine for the suite's per-test database clone."""
    async with postgres_async_engine(db_url) as opened:
        yield opened
