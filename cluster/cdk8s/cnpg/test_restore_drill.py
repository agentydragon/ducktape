import pytest_bazel
from cdk8s import Chart

from cluster.cdk8s.cnpg import cluster, restore_drill


def test_drill_reads_source_archive_and_never_writes_it(scratch_chart: Chart) -> None:
    source = cluster.PostgresRef.generated(name="test-db", namespace="test-data")
    spec = restore_drill.restore_drill(
        scratch_chart, "drill", source=source, database="test_app", owner="test_owner", size="1Gi"
    ).to_json()["spec"]

    (origin,) = spec["externalClusters"]
    assert spec["bootstrap"]["recovery"]["source"] == origin["name"]
    assert origin["plugin"]["name"] == cluster.BARMAN_PLUGIN
    # `backup.CnpgBackup` names the ObjectStore after the Cluster, and the server is the Cluster.
    assert origin["plugin"]["parameters"] == {"barmanObjectName": "test-db", "serverName": "test-db"}
    # Data safety: a WAL archiver here would write into the source's backup archive.
    assert "plugins" not in spec


if __name__ == "__main__":
    pytest_bazel.main()
