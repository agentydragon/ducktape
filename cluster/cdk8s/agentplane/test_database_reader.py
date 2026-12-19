"""The staged database reader can query reviewed tables under PostgreSQL authorization."""

from collections.abc import Iterator
from typing import Any

import psycopg
import pytest
import pytest_bazel
from more_itertools import one
from psycopg import sql

from cluster.cdk8s.agentplane.database_reader import grant_sql
from cluster.cdk8s.agentplane.reader_tables import READER_TABLES
from cluster.cdk8s.agentplane.service_database import READER_ROLE, SHADOW_ROLE, Database, role_secret_name
from cluster.cdk8s.testing.manifests import find_resource
from util.db_url import render_postgresql_url

pytest_plugins = ("testing.postgres_fixtures",)


@pytest.fixture
def grant_connections(empty_postgres_url: str) -> Iterator[tuple[psycopg.Connection, psycopg.Connection]]:
    dsn = render_postgresql_url(empty_postgres_url, "postgresql")
    password = "synthetic-postgres-password"
    owner_name = "fixture_owner"
    with psycopg.connect(dsn, autocommit=True) as admin:
        for role_name in (owner_name, READER_ROLE):
            admin.execute(
                sql.SQL("CREATE ROLE {} LOGIN PASSWORD {}").format(sql.Identifier(role_name), sql.Literal(password))
            )
        admin.execute(
            sql.SQL("ALTER DATABASE {} OWNER TO {}").format(
                sql.Identifier(admin.info.dbname), sql.Identifier(owner_name)
            )
        )
        admin.execute("CREATE TABLE public.extension_view_surrogate (data text)")
    with (
        psycopg.connect(dsn, user=owner_name, password=password, autocommit=True) as owner,
        psycopg.connect(dsn, user=READER_ROLE, password=password, autocommit=True) as reader,
    ):
        owner.execute("""
            CREATE TABLE public.reviewed (name text);
            INSERT INTO public.reviewed VALUES ('visible');
            CREATE TABLE public.restricted_tokens (token text);
            INSERT INTO public.restricted_tokens VALUES ('synthetic-token');
            CREATE VIEW public.tokens_view AS SELECT token FROM public.restricted_tokens;
            CREATE TABLE public.with_rls (name text);
            INSERT INTO public.with_rls VALUES ('hidden');
            ALTER TABLE public.with_rls ENABLE ROW LEVEL SECURITY;
        """)
        yield owner, reader


def test_shadow_access(staging_manifests: list[dict[str, Any]]) -> None:
    cluster = find_resource(staging_manifests, "Cluster", "postgres")
    login = one(role for role in cluster["spec"]["managed"]["roles"] if role["name"] == SHADOW_ROLE)
    assert login["login"]
    assert not login.get("inRoles")
    assert login["passwordSecret"]["name"] == role_secret_name(SHADOW_ROLE)
    job = find_resource(staging_manifests, "Job", "database-reader-grants-environments-environment-shadow")
    script = one(one(job["spec"]["template"]["spec"]["containers"])["args"])
    assert grant_sql(("sandbox_record", "runtime_assignment", "environment_template"), role=SHADOW_ROLE) in script
    role = find_resource(staging_manifests, "Role", "environment-shadow")
    assert {(resource, verb) for rule in role["rules"] for resource in rule["resources"] for verb in rule["verbs"]} == {
        ("pods", "get"),
        ("pods", "list"),
        ("persistentvolumeclaims", "get"),
        ("virtualmachines", "get"),
        ("virtualmachineinstances", "get"),
    }


def test_shadow_isolated_from_serving_dispatcher(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", "environment-shadow")["spec"]["template"]
    assert pod["spec"]["serviceAccountName"] == "environment-shadow"
    sessions = find_resource(staging_manifests, "Deployment", "sessions")["spec"]["template"]["spec"]
    assert pod["spec"]["imagePullSecrets"] == sessions["imagePullSecrets"]
    container = one(pod["spec"]["containers"])
    assert container["args"] == ["--environment-shadow-only"]
    assert [e["valueFrom"]["secretKeyRef"] for e in container["env"] if "valueFrom" in e] == [
        {"name": role_secret_name(SHADOW_ROLE), "key": "uri"}
    ]
    service = find_resource(staging_manifests, "Service", "sessions")
    assert not service["spec"]["selector"].items() <= pod["metadata"]["labels"].items()


def test_staging_database_reader_role(staging_manifests: list[dict[str, Any]]) -> None:
    cluster = find_resource(staging_manifests, "Cluster", "postgres")
    reader = one(role for role in cluster["spec"]["managed"]["roles"] if role["name"] == READER_ROLE)
    assert reader["ensure"] == "present"
    assert reader["login"]
    for attribute in ("inRoles", "superuser", "createRole", "createDb", "replication", "bypassrls"):
        assert not reader.get(attribute)
    credential = reader["passwordSecret"]["name"]
    # Proxy egress uses this role's password key.
    assert credential == role_secret_name(READER_ROLE)
    secret = find_resource(staging_manifests, "ExternalSecret", credential)
    assert secret["spec"]["target"]["template"]["data"]["username"] == READER_ROLE
    assert "password" in secret["spec"]["target"]["template"]["data"]


@pytest.mark.parametrize(
    ("database", "reviewed_table", "credential_tables"),
    [
        (Database.APP, "thread", {"operator_browser_session"}),
        (
            Database.ACTIONS,
            "action_request",
            {"action_push_delivery", "action_push_subscription", "mcp_linkage_flow", "mcp_oauth_token_state"},
        ),
        (Database.MCP_EDGE, "external_connection", {"connection_enrollment", "oauth_authorization", "oauth_token"}),
        (Database.EGRESS, "egress_decision", set()),
        (Database.NOTIFICATIONS, "github_pull_request", set()),
        (Database.HISTORY, "session_history", set()),
        (Database.SESSION_DISPATCHER, "session", set()),
        (Database.CENTRAL_SAMPLER, "sampler_session", set()),
        (Database.POLICY, "identity", set()),
        (Database.ENVIRONMENTS, "sandbox_record", set()),
    ],
)
def test_reader_tables_cover_service_data_and_exclude_credentials(
    database: Database, reviewed_table: str, credential_tables: set[str]
) -> None:
    allowed = READER_TABLES[database]
    assert reviewed_table in allowed
    assert credential_tables.isdisjoint(allowed)


def test_grant_jobs_use_only_their_database_owner_credentials(staging_manifests: list[dict[str, Any]]) -> None:
    cluster = find_resource(staging_manifests, "Cluster", "postgres")
    initdb = cluster["spec"]["bootstrap"]["initdb"]
    owners = {initdb["database"]: initdb["owner"]}
    owners.update(
        {
            manifest["spec"]["name"]: manifest["spec"]["owner"]
            for manifest in staging_manifests
            if manifest["kind"] == "Database" and manifest["spec"]["cluster"]["name"] == cluster["metadata"]["name"]
        }
    )
    for database, owner in owners.items():
        job = find_resource(staging_manifests, "Job", f"database-reader-grants-{database.replace('_', '-')}")
        pod = job["spec"]["template"]["spec"]
        assert pod["automountServiceAccountToken"] is False
        assert one(pod["volumes"])["secret"]["items"] == [{"key": "ca.crt", "path": "ca.crt"}]
        environment = {entry["name"]: entry for entry in one(pod["containers"])["env"]}
        assert environment["PGDATABASE"]["value"] == database
        assert environment["PGUSER"]["value"] == owner
        assert [entry["valueFrom"]["secretKeyRef"] for entry in environment.values() if "valueFrom" in entry] == [
            {"name": role_secret_name(owner), "key": "password"}
        ]


def test_database_reader_grants(grant_connections: tuple[psycopg.Connection, psycopg.Connection]) -> None:
    owner, reader = grant_connections
    # A Job starting before migrations must retry an unapplied grant transaction.
    with pytest.raises(psycopg.errors.UndefinedTable):
        owner.execute(sql.SQL(grant_sql(("reviewed", "not_yet_migrated"))))
    owner.execute("ROLLBACK")
    with pytest.raises(psycopg.errors.InsufficientPrivilege):
        reader.execute("SELECT name FROM public.reviewed")

    grants = grant_sql(("reviewed", "with_rls"))
    owner.execute(sql.SQL(grants))
    owner.execute(sql.SQL(grants))
    assert reader.execute("SELECT name FROM public.reviewed").fetchone() == ("visible",)
    assert reader.execute("SELECT name FROM public.with_rls").fetchall() == []

    owner.execute("CREATE TABLE public.future AS SELECT 'later' AS name")
    for statement in (
        "SELECT token FROM public.restricted_tokens",
        "SELECT token FROM public.tokens_view",
        "SELECT name FROM public.future",
        "SELECT data FROM public.extension_view_surrogate",
        "SELECT rolpassword FROM pg_catalog.pg_authid",
        "INSERT INTO public.reviewed (name) VALUES ('forbidden')",
        "CREATE TABLE public.forbidden (id int)",
        "SET ROLE fixture_owner",
    ):
        with pytest.raises(psycopg.errors.InsufficientPrivilege):
            reader.execute(sql.SQL(statement))

    with pytest.raises(psycopg.errors.RaiseException):
        owner.execute(sql.SQL(grant_sql(("tokens_view",))))
    owner.execute("ROLLBACK")
    owner.execute(sql.SQL(grant_sql(("with_rls",))))
    with pytest.raises(psycopg.errors.InsufficientPrivilege):
        reader.execute("SELECT name FROM public.reviewed")
    assert reader.execute("SELECT name FROM public.with_rls").fetchall() == []


if __name__ == "__main__":
    pytest_bazel.main()
