"""Run the staging CNPG queries with deterministic PostgreSQL statement counters."""

from typing import Any

import psycopg
import pytest_bazel
import yaml
from psycopg import sql

from cluster.cdk8s.testing.manifests import find_resource
from util.db_url import render_postgresql_url

pytest_plugins = ("testing.postgres_fixtures",)


def test_wal_by_table(staging_manifests: list[dict[str, Any]], empty_postgres_url: str) -> None:
    config = find_resource(staging_manifests, "ConfigMap", "postgres-sampler-wal-queries")
    assert config["metadata"]["labels"]["cnpg.io/reload"] == "true"
    queries = yaml.safe_load(config["data"]["queries"])
    with psycopg.connect(render_postgresql_url(empty_postgres_url, "postgresql"), autocommit=True) as db:
        # Use the installed extension's column names and types without relying on its
        # preload settings or nondeterministic amounts of WAL and full-page images.
        db.execute("CREATE EXTENSION pg_stat_statements")
        db.execute("CREATE TEMP TABLE pg_stat_statements (LIKE public.pg_stat_statements)")
        db.execute("CREATE TEMP TABLE pg_stat_statements_info (LIKE public.pg_stat_statements_info)")
        for name in ("wal_test_one", "wal_test_two"):
            db.execute(sql.SQL("CREATE DATABASE {}").format(sql.Identifier(name)))

        def statement(database: str, query: str | None, wal: int, *, top: bool = True) -> None:
            db.execute(
                """
                INSERT INTO pg_stat_statements (dbid, toplevel, query, wal_bytes, wal_fpi, calls, rows)
                SELECT oid, %s, %s, %s, 2, 3, 4 FROM pg_database WHERE datname = %s
                """,
                (top, query, wal, database),
            )

        # Every table a statement writes, sorted and once each, whichever CTE or main DML writes it.
        statement(
            "wal_test_one",
            "WITH appended AS (INSERT INTO appended_event VALUES ($1)) UPDATE session_cursor SET cursor=$2",
            10,
        )
        statement(
            "wal_test_one",
            """WITH queued AS (INSERT INTO session_cursor VALUES ($1) RETURNING id),
                    touched AS (UPDATE session_cursor SET seen=$2)
               MERGE INTO appended_event AS e USING queued AS q ON e.id = q.id
               WHEN MATCHED THEN UPDATE SET id = q.id""",
            15,
        )
        statement("wal_test_one", 'insert  into public."appended_event"(entry) values ($1)', 20)
        statement("wal_test_one", "DELETE FROM ONLY appended_event WHERE id=$1", 30)
        statement("wal_test_one", "INSERT INTO archive.old_event VALUES ($1) ON CONFLICT (id) DO UPDATE SET id=$1", 40)
        statement("wal_test_one", "SELECT begin_attempt($1, $2)", 50)
        statement("wal_test_one", "SELECT archive.rotate($1)", 55)
        statement("wal_test_one", "SELECT pg_advisory_xact_lock($1)", 60)
        statement("wal_test_one", "SELECT EXISTS (SELECT $1 FROM job WHERE id=$2 FOR UPDATE)", 70)
        statement("wal_test_one", "SELECT * FROM job FOR UPDATE SKIP LOCKED", 80)
        statement("wal_test_one", None, 90)
        statement("wal_test_one", "UPDATE job SET state=$1", 1000, top=False)
        statement("wal_test_two", "INSERT INTO appended_event VALUES ($1)", 2000)

        by_table = queries["sampler_wal_table"]
        result = db.execute(sql.SQL(by_table["query"]))
        assert result.description is not None
        assert [col.name for col in result.description] == [key for metric in by_table["metrics"] for key in metric]
        assert sorted(result.fetchall()) == sorted(
            [
                ("wal_test_one", "appended_event + session_cursor", 25, 4, 6, 8),
                ("wal_test_one", "appended_event", 50, 4, 6, 8),
                ("wal_test_one", "archive.old_event", 40, 2, 3, 4),
                ("wal_test_one", "begin_attempt()", 50, 2, 3, 4),
                ("wal_test_one", "archive.rotate()", 55, 2, 3, 4),
                ("wal_test_one", "other", 300, 8, 12, 16),
                ("wal_test_two", "appended_event", 2000, 2, 3, 4),
            ]
        )

        db.execute("INSERT INTO pg_stat_statements_info (dealloc, stats_reset) VALUES (5, to_timestamp(123456))")
        assert db.execute(sql.SQL(queries["sampler_wal_statements"]["query"])).fetchone() == (5, 123456)


if __name__ == "__main__":
    pytest_bazel.main()
