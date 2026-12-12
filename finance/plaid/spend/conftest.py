"""Postgres database fixture wiring for the Spend Service tests."""

from __future__ import annotations

from collections.abc import Iterator

import pytest
from sqlalchemy import create_engine
from sqlalchemy.engine import Engine

from finance.plaid.db.testing import db_url, plaid_database_template, session_factory
from testing.postgres_fixtures import (
    database_clones,
    database_names,
    postgres_admin_url,
    postgres_container,
    postgres_image,
)
from util.db_url import render_postgresql_url

# SQLAlchemy loads psycopg from the URL scheme at runtime.
# gazelle:include_dep @pypi//psycopg


@pytest.fixture
def postgres_url(db_url: str) -> str:
    """Return the cloned Plaid database URL in a driver-neutral form."""
    return render_postgresql_url(db_url, "postgresql")


@pytest.fixture
def postgres_engine(postgres_url: str) -> Iterator[Engine]:
    engine = create_engine(render_postgresql_url(postgres_url, "postgresql+psycopg"))
    try:
        yield engine
    finally:
        engine.dispose()
