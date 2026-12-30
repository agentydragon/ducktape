"""Verify concurrent Plaid storage startups serialize their migrations."""

from __future__ import annotations

import asyncio

import pytest_bazel
from sqlalchemy import Engine, text

from finance.plaid.db.link_store import PlaidLinkStorage
from util.db_url import render_postgresql_url


async def test_concurrent_initialization_serializes_migrations(empty_postgres_engine: Engine) -> None:
    async_url = render_postgresql_url(empty_postgres_engine.url, "postgresql+asyncpg")
    stores = await asyncio.gather(PlaidLinkStorage.initialize(async_url), PlaidLinkStorage.initialize(async_url))
    try:
        with empty_postgres_engine.begin() as connection:
            assert connection.scalar(text("SELECT count(*) FROM holding_captures")) == 0
            assert (
                connection.scalar(
                    text(
                        "SELECT is_nullable FROM information_schema.columns WHERE table_schema = current_schema() "
                        "AND table_name = 'holding_snapshots' AND column_name = 'capture_id'"
                    )
                )
                == "NO"
            )
    finally:
        await asyncio.gather(*(store.close() for store in stores))


if __name__ == "__main__":
    pytest_bazel.main()
