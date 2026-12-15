"""Check the upgraded schema and repeat-upgrade stability.

Only a disposable testcontainer database is used; no deployed database is contacted.
"""

import pytest_bazel
from sqlalchemy import Engine, text
from testcontainers.community.postgres import PostgresContainer

from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from props.db.setup import upgrade_database
from testing.postgres import PUBLIC_RELATION_IDENTITIES
from testing.postgres_fixtures import dump_schema_for_migration_check

pytest_plugins = ["testing.postgres_fixtures"]


def test_schema_baseline(postgres_container: PostgresContainer, empty_postgres_engine: Engine) -> None:
    database = empty_postgres_engine.url.database
    assert database is not None
    upgrade_database(empty_postgres_engine)
    before = dump_schema_for_migration_check(postgres_container, database)
    (undeclared_outputs_dir() / "props_schema.sql").write_text(before)
    with empty_postgres_engine.connect() as conn:
        objects = conn.execute(PUBLIC_RELATION_IDENTITIES).all()
        salt = conn.scalar(text("SELECT salt FROM agent_role_salt WHERE id = 1"))
        assert salt is not None
        assert len(salt) == 32
        assert conn.scalar(text("SELECT relispopulated FROM pg_class WHERE oid = 'examples'::regclass"))
        assert conn.scalar(text("SELECT rolbypassrls FROM pg_roles WHERE rolname = 'evaluator_base'")) is False
        assert conn.scalar(text("SELECT pg_has_role('evaluator', 'evaluator_base', 'MEMBER')"))
    upgrade_database(empty_postgres_engine)
    assert dump_schema_for_migration_check(postgres_container, database) == before
    with empty_postgres_engine.connect() as conn:
        assert conn.scalar(text("SELECT salt FROM agent_role_salt WHERE id = 1")) == salt
        assert conn.execute(PUBLIC_RELATION_IDENTITIES).all() == objects


if __name__ == "__main__":
    pytest_bazel.main()
