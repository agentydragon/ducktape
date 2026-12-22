"""Fixture writes must leave complete typed records even before the JSON fallback is retired."""

from uuid import uuid4

import asyncpg
import pytest_bazel

from agentplane.controlplane.environments.testing.sandbox_records import SandboxRecords
from util.db_url import render_postgresql_url

# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = ["testing.postgres_fixtures"]


async def test_fixture_publishes_complete_records(empty_postgres_url: str) -> None:
    records = SandboxRecords(empty_postgres_url)
    await records.initialize()
    identity = uuid4()
    pod = str(uuid4())
    connection = await asyncpg.connect(
        render_postgresql_url(empty_postgres_url, "postgresql"), server_settings={"search_path": "environment_records"}
    )

    async def check(generation: int, incarnation: str | None, *, deleting: bool = False) -> None:
        row = await connection.fetchrow(
            """SELECT r.acting_identity_uid, s.spec_generation, s.delete_requested_at, l.incarnation_uid, d.details_proto
            FROM sandbox_record r JOIN environment_spec s ON r.uid=s.environment_uid
            JOIN environment_lifecycle l USING (environment_uid)
            JOIN environment_record_details d USING (environment_uid)"""
        )
        assert row is not None
        assert row["acting_identity_uid"] == identity
        assert row["spec_generation"] == generation
        assert (row["delete_requested_at"] is not None) == deleting
        assert row["incarnation_uid"] == incarnation
        assert row["details_proto"] is not None

    try:
        await records.create(
            "ns",
            "test",
            {"template": "test", "running": True, "identity": {"name": "actor"}},
            identity_uid=str(identity),
        )
        await check(1, None)
        await records.patch_status("ns", "test", {"incarnation": {"name": "test", "uid": pod}})
        await check(1, pod)
        await records.patch_spec("ns", "test", {"wakeOnSend": True})
        await check(2, pod)
        await records.request_deletion("ns", "test")
        await check(3, pod, deleting=True)
        result = await records.get("ns", "test")
        assert result is not None
        assert result["spec"]["wakeOnSend"]
        assert result["status"]["incarnation"]["uid"] == pod
    finally:
        await connection.close()


if __name__ == "__main__":
    pytest_bazel.main()
