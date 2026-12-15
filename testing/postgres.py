"""PostgreSQL test database utilities for isolated databases and migrated templates.

For suites that need a migrated schema but isolated writable state per test, create and migrate one
template for the session, then clone it into a fresh database for each case. Import the shared
fixtures directly into the owning package conftest; keep this wiring local to the suites that need
Postgres so unrelated tests do not load Docker or migration dependencies.

```python
from testing.postgres_fixtures import (
    database_clones, database_names, migrated_database_fixtures, postgres_admin_url, postgres_container,
    postgres_image,
)


database_template, db_url = migrated_database_fixtures(SERVICE_RUNNER, drivername="postgresql+asyncpg")
```

`database_names` allocates safe, deterministic, unique names from the current pytest node id. Use it
directly when a test needs a name but manages database retention or teardown itself. `database_clones`
owns an `ExitStack` for the test and drops every clone after dependent fixtures finish; specify each
clone's SQLAlchemy driver explicitly. The shared `postgres_admin_url` uses psycopg, and callers can
use `make_url` to preserve its credentials and query parameters while changing drivers.
`postgres_container` uses the session-scoped `postgres_image` fixture, which defaults to PostgreSQL 18;
override it in a suite that needs another image, such as pgvector.

`migrated_database_fixtures` returns both fixtures: one session migration template and one fresh
clone URL per test. Bind both at module scope. `template_name` and `url_name` select explicit pytest
fixture names when composing multiple services; the SQL database name derives from the template
fixture name. For setup that also needs role creation,
a source template, or extensions, compose `migrated_database_template` inside an explicit fixture.
For application-specific initialization that is not a `MigrationRunner`, use
`PostgresDatabaseTemplate` directly and perform that initialization once on `template.url`. It also
supports `template=` when one test schema must extend another. For tests that apply their own migrations to an empty database,
request `empty_postgres_url` or its sync SQLAlchemy engine `empty_postgres_engine`. Both fixtures
share the same per-test database.

PostgreSQL refuses to clone a template while it has open connections. Let migration engines and
pools close before the first clone, and keep the template connection-free afterwards. Schema-level
objects and extensions are copied with the database. Cluster roles are shared by every database;
database-level settings and privileges should be applied explicitly to each clone when a test needs
them. For resources outside the database that must be removed first, such as an inactive logical
replication slot, compose a cleanup context inside the clone context. Put a service context inside
that when the service must stop before slot cleanup; context exit then proceeds service, slot, clone.

Pass `DatabaseNames` to try another candidate after a database-name collision. A fixed
name fails on collision. For callers that own clone retention, `create_clone` registers
the force-drop on their `ExitStack`; the helper leaves databases it did not create alone.
"""

from __future__ import annotations

import re
from collections.abc import Iterator, Sequence
from contextlib import AbstractContextManager, ExitStack, contextmanager
from hashlib import sha256

from sqlalchemy import create_engine, text
from sqlalchemy.engine import make_url
from sqlalchemy.exc import DBAPIError

from util.db_migrations import MigrationRunner
from util.db_url import render_postgresql_url

# The dialect is chosen by the admin_url scheme the caller passes; SQLAlchemy loads it at runtime,
# so gazelle cannot see the dependency.
# gazelle:include_dep @pypi//psycopg
# gazelle:include_dep @pypi//psycopg2_binary

_TERMINATE_SQL = text(
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = :db_name AND pid <> pg_backend_pid()"
)

_SAFE_DB_NAME = re.compile(r"^[a-zA-Z0-9_]+$")

PUBLIC_RELATION_IDENTITIES = text(
    "SELECT oid, relname FROM pg_class WHERE relnamespace = 'public'::regnamespace ORDER BY oid"
)


def database_name_for_test(node_id: str, *, counter: int | None = None) -> str:
    """Return a readable, collision-resistant PostgreSQL identifier for a pytest node id.

    ``counter`` lets one test allocate several independent databases without relying on randomness.
    """
    identity = node_id if counter is None else f"{node_id}_{counter}"
    readable = re.sub(r"[^a-zA-Z0-9_]+", "_", identity).strip("_") or "test"
    suffix = sha256(identity.encode()).hexdigest()[:10]
    return f"{readable[:52].rstrip('_')}_{suffix}"


class DatabaseNames:
    """Allocate safe, distinct PostgreSQL database names for one pytest node."""

    def __init__(self, node_id: str) -> None:
        self.node_id = node_id
        self._counter = 0

    def __call__(self) -> str:
        name = database_name_for_test(self.node_id, counter=self._counter)
        self._counter += 1
        return name


class DatabaseClones:
    """Own per-test template clones and drop them together when their pytest fixture ends."""

    def __init__(self, names: DatabaseNames) -> None:
        self._names = names
        self._stack = ExitStack()

    def __enter__(self) -> DatabaseClones:
        return self

    def __exit__(self, *_exc: object) -> None:
        self._stack.close()

    def clone(self, template: PostgresDatabaseTemplate, *, drivername: str) -> str:
        """Create and register a writable clone, returning its URL with the requested driver."""
        url = template.create_clone(self._names(), cleanup=self._stack)
        return render_postgresql_url(url, drivername)


def _database_url(admin_url: str, db_name: str) -> str:
    return make_url(admin_url).set(database=db_name).render_as_string(hide_password=False)


def _require_safe_db_name(db_name: str) -> None:
    """Raise if db_name contains characters outside [a-zA-Z0-9_]."""
    if not _SAFE_DB_NAME.match(db_name):
        raise ValueError(f"Unsafe database name for test teardown: {db_name!r} (must match [a-zA-Z0-9_]+)")


def create_database_sync(
    admin_url: str, db_name: str, *, extensions: Sequence[str] = (), template: str | None = None
) -> str:
    """Create a database and its extensions, returning its URL.

    Extensions are installed here rather than by whatever runs migrations because the interesting
    ones are untrusted — pgvector among them — so only a superuser can install them, which in a
    deployment means the operator that owns the cluster rather than the application's own role.
    When ``template`` is set, the database starts as a physical copy of that database.
    """
    _require_safe_db_name(db_name)
    if template is not None:
        _require_safe_db_name(template)
    admin_engine = create_engine(admin_url, isolation_level="AUTOCOMMIT")
    try:
        with admin_engine.connect() as conn:
            template_clause = f' TEMPLATE "{template}"' if template is not None else ""
            conn.execute(text(f'CREATE DATABASE "{db_name}"{template_clause}'))
    finally:
        admin_engine.dispose()

    db_url = _database_url(admin_url, db_name)
    try:
        if extensions:
            engine = create_engine(db_url, isolation_level="AUTOCOMMIT")
            try:
                with engine.connect() as conn:
                    for extension in extensions:
                        conn.execute(text(f'CREATE EXTENSION IF NOT EXISTS "{extension}"'))
            finally:
                engine.dispose()
    except BaseException:
        # The caller has not received the database yet, so its cleanup is not registered.
        force_drop_database_sync(admin_url, db_name)
        raise
    return db_url


def force_drop_database_sync(admin_url: str, db_name: str) -> None:
    """Terminate all connections to db_name and drop it (sync).

    Creates a temporary AUTOCOMMIT engine from admin_url. Intended for test teardown.
    """
    _require_safe_db_name(db_name)
    engine = create_engine(admin_url, isolation_level="AUTOCOMMIT")
    try:
        with engine.connect() as conn:
            conn.execute(_TERMINATE_SQL, {"db_name": db_name})
            conn.execute(text(f'DROP DATABASE IF EXISTS "{db_name}"'))
    finally:
        engine.dispose()


def _is_database_name_conflict(error: DBAPIError) -> bool:
    sqlstate = getattr(error.orig, "sqlstate", None) or getattr(error.orig, "pgcode", None)
    constraint = getattr(getattr(error.orig, "diag", None), "constraint_name", None)
    # Concurrent CREATE DATABASE commands can race past PostgreSQL's name precheck
    # and hit the unique index on pg_database.datname instead.
    return sqlstate == "42P04" or (sqlstate == "23505" and constraint == "pg_database_datname_index")


def _create_owned_database(
    admin_url: str, db_name: str | DatabaseNames, cleanup: ExitStack, *, template: str | None = None
) -> str:
    name = db_name if isinstance(db_name, str) else db_name()
    while True:
        try:
            url = create_database_sync(admin_url, name, template=template)
            break
        except DBAPIError as error:
            if isinstance(db_name, str) or not _is_database_name_conflict(error):
                raise
            name = db_name()

    cleanup.callback(force_drop_database_sync, admin_url, name)
    return url


@contextmanager
def create_temporary_database(
    admin_url: str, db_name: str | DatabaseNames, *, template: str | None = None
) -> Iterator[str]:
    """Create a database for a context and force-drop it when the context exits."""
    with ExitStack() as cleanup:
        yield _create_owned_database(admin_url, db_name, cleanup, template=template)


class PostgresDatabaseTemplate:
    """A migrated database that tests can clone into isolated writable databases.

    Create and migrate one template per session, then clone it once per test. A template can itself
    be based on another template, which lets an integration suite add a second service's schema
    once without repeating the first service's migrations.
    """

    def __init__(
        self, admin_url: str, template_name: str, *, template: str | None = None, extensions: Sequence[str] = ()
    ) -> None:
        self.admin_url = admin_url
        self.template_name = template_name
        self.source_template = template
        self.extensions = tuple(extensions)

    def __enter__(self) -> PostgresDatabaseTemplate:
        create_database_sync(
            self.admin_url, self.template_name, extensions=self.extensions, template=self.source_template
        )
        return self

    def __exit__(self, *_exc: object) -> None:
        force_drop_database_sync(self.admin_url, self.template_name)

    @property
    def url(self) -> str:
        """Template URL, retaining the driver's scheme and connection query parameters."""
        return _database_url(self.admin_url, self.template_name)

    def clone(self, db_name: str | DatabaseNames) -> AbstractContextManager[str]:
        """Open a writable copy and force-drop it when the context exits."""
        return create_temporary_database(self.admin_url, db_name, template=self.template_name)

    def create_clone(self, db_name: str | DatabaseNames, *, cleanup: ExitStack) -> str:
        """Create a writable copy owned by the caller's cleanup stack."""
        return _create_owned_database(self.admin_url, db_name, cleanup, template=self.template_name)


@contextmanager
def migrated_database_template(
    admin_url: str,
    template_name: str,
    runner: MigrationRunner,
    *,
    template: str | None = None,
    extensions: Sequence[str] = (),
) -> Iterator[PostgresDatabaseTemplate]:
    """Create a template, apply its migration history once, and clean up on exit."""
    with PostgresDatabaseTemplate(
        admin_url, template_name, template=template, extensions=extensions
    ) as migrated_template:
        runner.apply(migrated_template.url)
        yield migrated_template
