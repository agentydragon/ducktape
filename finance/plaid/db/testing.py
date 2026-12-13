"""Shared fixtures and receipts for the Plaid PostgreSQL tests."""

from __future__ import annotations

from collections.abc import AsyncIterator

import pytest
import pytest_asyncio
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from finance.plaid.db.link_store import ApiEvent, PlaidLinkStorage
from finance.plaid.db.models import async_session_factory
from testing.postgres import DatabaseClones, PostgresDatabaseTemplate
from testing.sqlalchemy_engines import managed_async_engine
from util.db_url import render_postgresql_url

# SQLAlchemy loads asyncpg from the URL scheme; Gazelle cannot infer the dependency.
# gazelle:include_dep @pypi//asyncpg
# SQLAlchemy loads psycopg from the admin URL scheme; Gazelle cannot infer that dependency either.
# gazelle:include_dep @pypi//psycopg


@pytest_asyncio.fixture(scope="session", loop_scope="session")
async def plaid_database_template(postgres_admin_url: str) -> AsyncIterator[PostgresDatabaseTemplate]:
    """Migrate the Plaid schema once per test process; callers clone it per test."""
    with PostgresDatabaseTemplate(postgres_admin_url, "plaid_test_template") as template:
        async_url = render_postgresql_url(template.url, "postgresql+asyncpg")
        storage = await PlaidLinkStorage.initialize(async_url)
        await storage.close()
        yield template


@pytest.fixture
def db_url(plaid_database_template: PostgresDatabaseTemplate, database_clones: DatabaseClones) -> str:
    """A fresh writable clone of the migrated Plaid schema for this test."""
    return database_clones.clone(plaid_database_template, drivername="postgresql+asyncpg")


@pytest.fixture
async def session_factory(db_url: str) -> AsyncIterator[async_sessionmaker[AsyncSession]]:
    """Open Plaid sessions against this test's migrated clone."""
    engine, factory = async_session_factory(db_url)
    async with managed_async_engine(engine):
        yield factory


async def record_holdings_event(storage: PlaidLinkStorage, item_id: str) -> int:
    return await storage.record_api_event(
        ApiEvent(
            endpoint="investments/holdings/get",
            item_id=item_id,
            status="ok",
            request_json={},
            response_json={"accounts": [], "securities": [], "holdings": []},
        )
    )
