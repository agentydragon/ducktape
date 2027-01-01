"""Check the shared PostgreSQL chart and staging settings."""

from collections.abc import Callable
from dataclasses import replace
from typing import Any

import pytest
import pytest_bazel
from cdk8s import App, Chart

from cluster.cdk8s.agentplane import database, staging
from cluster.cdk8s.cnpg import cluster as cnpg
from cluster.cdk8s.testing.manifests import find_resource


def test_retired_reader_cannot_log_in(staging_manifests: list[dict[str, Any]]) -> None:
    postgres = find_resource(staging_manifests, "Cluster", "postgres", namespace=staging.ENV.namespace)
    [reader] = [role for role in postgres["spec"]["managed"]["roles"] if role["name"] == "agentplane_reader"]
    assert (reader["ensure"], reader["login"]) == ("present", False)


def test_staging_provisions_code_mode_login_for_existing_database(staging_manifests: list[dict[str, Any]]) -> None:
    namespace = staging.ENV.namespace
    postgres = find_resource(staging_manifests, "Cluster", "postgres", namespace=namespace)
    role_name = database.CODE_MODE_SUPERVISOR_ROLE
    [role] = [role for role in postgres["spec"]["managed"]["roles"] if role["name"] == role_name]
    assert (role["ensure"], role["login"], role["inherit"]) == ("present", True, False)
    assert not role.get("inRoles")
    assert not any(role.get(flag) for flag in ("superuser", "createdb", "createrole", "replication", "bypassrls"))

    database_resource = find_resource(staging_manifests, "Database", "central-sampler", namespace=namespace)
    assert database_resource["spec"]["owner"] != role_name
    assert all(
        resource["spec"]["owner"] != role_name
        for resource in staging_manifests
        if resource.get("kind") == "Database" and resource["metadata"]["namespace"] == namespace
    )
    secret_name = role["passwordSecret"]["name"]
    credentials = find_resource(staging_manifests, "ExternalSecret", secret_name, namespace=namespace)
    data = credentials["spec"]["target"]["template"]["data"]
    assert data["username"] == role_name
    assert data["dbname"] == database_resource["spec"]["name"]
    assert data["uri"].startswith(f"postgresql://{role_name}:")
    assert data["uri"].endswith(f"/{data['dbname']}")


def test_code_mode_supervisor_login_requires_central_sampler(scratch_app_factory: Callable[[], App]) -> None:
    chart = Chart(scratch_app_factory(), "agentplane-db-test")
    env = replace(staging.ENV, central_sampler=None)
    props = database.DbProps(
        instances=1, wal_archive=False, profile=cnpg.OVH_PIRAEUS_SSD, code_mode_supervisor_login=True
    )
    with pytest.raises(ValueError, match="code_mode_supervisor_login requires central_sampler"):
        database.Db(chart, "db", env, props)


def test_staging_postgres_uses_lz4(staging_manifests: list[dict[str, Any]]) -> None:
    postgres = find_resource(staging_manifests, "Cluster", "postgres", namespace=staging.ENV.namespace)
    assert postgres["spec"]["postgresql"]["parameters"]["wal_compression"] == "lz4"


def test_staging_postgres_adds_sampler_wal_queries_without_replacing_cnpg_defaults(
    staging_manifests: list[dict[str, Any]],
) -> None:
    postgres = find_resource(staging_manifests, "Cluster", "postgres", namespace=staging.ENV.namespace)
    query_maps = postgres["spec"]["monitoring"]["customQueriesConfigMap"]
    assert query_maps == [
        {"key": "queries", "name": "cnpg-default-monitoring"},
        {"key": "queries", "name": "postgres-sampler-wal-queries"},
    ]
    config = find_resource(
        staging_manifests, "ConfigMap", "postgres-sampler-wal-queries", namespace=staging.ENV.namespace
    )
    query = config["data"]["queries"]
    assert "JOIN pg_catalog.pg_database AS d ON d.oid = s.dbid" in query
    assert "WHERE s.toplevel" in query
    assert "FROM pg_catalog.pg_stat_wal" in query


def test_wal_compression_is_unset_without_an_explicit_choice(scratch_app_factory: Callable[[], App]) -> None:
    chart = Chart(scratch_app_factory(), "agentplane-db-test")
    database.Db(
        chart, "db", staging.ENV, database.DbProps(instances=1, wal_archive=False, profile=cnpg.OVH_PIRAEUS_SSD)
    )
    postgres = find_resource(chart.to_json(), "Cluster", "postgres", namespace=staging.ENV.namespace)
    assert "wal_compression" not in postgres["spec"]["postgresql"]["parameters"]
    assert all(role["name"] != database.CODE_MODE_SUPERVISOR_ROLE for role in postgres["spec"]["managed"]["roles"])


def test_wal_queries_are_not_attached_without_central_sampler(scratch_app_factory: Callable[[], App]) -> None:
    chart = Chart(scratch_app_factory(), "agentplane-db-test")
    database.Db(
        chart,
        "db",
        replace(staging.ENV, central_sampler=None),
        database.DbProps(instances=1, wal_archive=False, profile=cnpg.OVH_PIRAEUS_SSD),
    )
    resources = chart.to_json()
    postgres = find_resource(resources, "Cluster", "postgres", namespace=staging.ENV.namespace)
    assert "customQueriesConfigMap" not in postgres["spec"]["monitoring"]
    assert not any(
        resource.get("kind") == "ConfigMap"
        and resource.get("metadata", {}).get("name") == "postgres-sampler-wal-queries"
        for resource in resources
    )


if __name__ == "__main__":
    pytest_bazel.main()
