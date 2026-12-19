"""Run the staging CNPG queries with deterministic PostgreSQL statement counters."""

from typing import Any

import psycopg
import pytest_bazel
import yaml
from psycopg import sql

from cluster.cdk8s.testing.manifests import find_resource
from util.db_url import render_postgresql_url

pytest_plugins = ("testing.postgres_fixtures",)


def test_wal_family(staging_manifests: list[dict[str, Any]], empty_postgres_url: str) -> None:
    config = find_resource(staging_manifests, "ConfigMap", "postgres-sampler-wal-queries")
    assert config["metadata"]["labels"]["cnpg.io/reload"] == "true"
    queries = yaml.safe_load(config["data"]["queries"])
    with psycopg.connect(render_postgresql_url(empty_postgres_url, "postgresql"), autocommit=True) as db:
        # Use the installed extension's column names and types without relying on its
        # preload settings or nondeterministic amounts of WAL and full-page images.
        db.execute("CREATE EXTENSION pg_stat_statements")
        db.execute("CREATE TEMP TABLE pg_stat_statements (LIKE public.pg_stat_statements)")
        db.execute("CREATE TEMP TABLE pg_stat_statements_info (LIKE public.pg_stat_statements_info)")
        for name in ("central_sampler", "sandbox_service", "notifications", "actions"):
            db.execute(sql.SQL("CREATE DATABASE {}").format(sql.Identifier(name)))

        def statement(database: str, query: str | None, wal: int, *, top: bool = True) -> None:
            db.execute(
                """
                INSERT INTO pg_stat_statements (dbid, toplevel, query, wal_bytes, wal_fpi, calls, rows)
                SELECT oid, %s, %s, %s, 2, 3, 4 FROM pg_database WHERE datname = %s
                """,
                (top, query, wal, database),
            )

        statement(
            "central_sampler",
            "WITH appended AS (INSERT INTO sampler_event VALUES ($1)) UPDATE sampler_session SET cursor=$2",
            10,
        )
        statement("central_sampler", 'insert  into public."sampler_event"(entry) values ($1)', 20)
        statement(
            "central_sampler",
            "WITH installed AS (INSERT INTO sampler_event_block VALUES ($1)) DELETE FROM sampler_event",
            30,
        )
        statement("central_sampler", "DELETE FROM sampler_event WHERE session_id=$1", 40)
        statement("central_sampler", "INSERT INTO sampler_intent VALUES ($1) ON CONFLICT DO UPDATE SET id=$1", 50)
        statement("central_sampler", "UPDATE sampler_intent SET result_json=$1", 60)
        statement("central_sampler", "UPDATE sampler_intent SET result_json=$1", 1000, top=False)
        statement("central_sampler", "SELECT sampler_begin_provider_attempt($1, $2)", 65)
        statement("central_sampler", "SELECT sampler_begin_provider_attempt_extra($1)", 66)
        statement("sandbox_service", "INSERT INTO session_event_block VALUES ($1)", 70)
        statement("sandbox_service", "DELETE FROM thread_payload_chunk", 80)
        statement("sandbox_service", "INSERT INTO sampler_event VALUES ($1)", 90)
        statement(
            "notifications",
            """WITH prior AS (SELECT position FROM github_delivery),
                    inserted AS (INSERT INTO github_delivery VALUES ($1) RETURNING position),
                    queued AS (INSERT INTO github_delivery_work SELECT * FROM inserted)
               SELECT * FROM inserted""",
            100,
        )
        statement(
            "notifications",
            "WITH claims AS (SELECT id FROM subscription s FOR UPDATE OF s SKIP LOCKED)\nUPDATE subscription SET next_attempt=$1",
            110,
        )
        statement("notifications", "SELECT * FROM subscription FOR UPDATE SKIP LOCKED", 120)
        statement("notifications", "INSERT INTO github_delivery_unrecognized VALUES ($1)", 130)
        statement("notifications", None, 140)
        statement("actions", "INSERT INTO github_delivery VALUES ($1)", 2000)

        family = queries["sampler_wal_family"]
        result = db.execute(sql.SQL(family["query"]))
        assert result.description is not None
        assert [col.name for col in result.description] == [key for metric in family["metrics"] for key in metric]
        assert sorted(result.fetchall()) == sorted(
            [
                ("central_sampler", "journal_append", 30, 4, 6, 8),
                ("central_sampler", "journal_pack", 30, 2, 3, 4),
                ("central_sampler", "journal_maintenance", 40, 2, 3, 4),
                ("central_sampler", "intent_insert", 50, 2, 3, 4),
                ("central_sampler", "intent_state", 60, 2, 3, 4),
                ("central_sampler", "provider", 65, 2, 3, 4),
                ("central_sampler", "other", 66, 2, 3, 4),
                ("sandbox_service", "journal_pack", 70, 2, 3, 4),
                ("sandbox_service", "thread_payload", 80, 2, 3, 4),
                ("sandbox_service", "other", 90, 2, 3, 4),
                ("notifications", "receipt_ingest", 100, 2, 3, 4),
                ("notifications", "subscriptions", 110, 2, 3, 4),
                ("notifications", "other", 390, 6, 9, 12),
            ]
        )

        db.execute("INSERT INTO pg_stat_statements_info (dealloc, stats_reset) VALUES (5, to_timestamp(123456))")
        assert db.execute(sql.SQL(queries["sampler_wal_statements"]["query"])).fetchone() == (5, 123456)


if __name__ == "__main__":
    pytest_bazel.main()
