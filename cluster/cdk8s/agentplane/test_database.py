"""The staging PostgreSQL WAL compression trial is explicit and opt-in."""

from collections.abc import Callable
from typing import Any

import pytest_bazel
from cdk8s import App, Chart

from cluster.cdk8s.agentplane import database, staging
from cluster.cdk8s.cnpg import cluster as cnpg
from cluster.cdk8s.testing.manifests import find_resource


def test_staging_postgres_uses_lz4(staging_manifests: list[dict[str, Any]]) -> None:
    postgres = find_resource(staging_manifests, "Cluster", "postgres", namespace=staging.ENV.namespace)
    assert postgres["spec"]["postgresql"]["parameters"]["wal_compression"] == "lz4"


def test_wal_compression_is_unset_without_an_explicit_choice(scratch_app_factory: Callable[[], App]) -> None:
    chart = Chart(scratch_app_factory(), "agentplane-db-test")
    database.Db(
        chart, "db", staging.ENV, database.DbProps(instances=1, wal_archive=False, profile=cnpg.OVH_PIRAEUS_SSD)
    )
    postgres = find_resource(chart.to_json(), "Cluster", "postgres", namespace=staging.ENV.namespace)
    assert "wal_compression" not in postgres["spec"]["postgresql"]["parameters"]


if __name__ == "__main__":
    pytest_bazel.main()
