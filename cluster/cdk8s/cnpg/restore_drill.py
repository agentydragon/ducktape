"""A throwaway CNPG Cluster recovered from another Cluster's barman-cloud backups, proving they
restore. Prints the manifest; the operator applies, checks and deletes it per
cluster/docs/runbooks/cnpg_restore_drill.md. Nothing here joins a Flux Kustomization."""

from __future__ import annotations

import argparse

import yaml
from cdk8s import ApiObjectMetadata, App, Chart
from cnpg_cluster_crds.io.cnpg.postgresql import (
    Cluster,
    ClusterSpec,
    ClusterSpecBootstrap,
    ClusterSpecBootstrapRecovery,
    ClusterSpecExternalClusters,
    ClusterSpecExternalClustersPlugin,
    ClusterSpecStorage,
)
from constructs import Construct

from cluster.cdk8s import piraeus_storage
from cluster.cdk8s.cnpg import cluster

_SOURCE = "origin"


def restore_drill(
    scope: Construct, id: str, *, source: cluster.PostgresRef, database: str, owner: str, size: str
) -> Cluster:
    """A one-instance Cluster `<source>-restore-drill` beside `source`, bootstrapped by replaying
    its latest base backup and all archived WAL from the ObjectStore `backup.CnpgBackup` names
    `source.name`. The plugin resolves `barmanObjectName` in the Cluster's own namespace, so the
    drill runs in `source.namespace`. It declares no `plugins`: it never archives WAL or backs up,
    so it cannot write into the source's archive. Its volume is on a Delete StorageClass so
    deleting the drill frees the disk. `database`/`owner` name the source's application database
    and role (cluster/docs/cnpg_conventions.md R6). `POSTGRES_IMAGE` must be the source's major
    version."""
    return Cluster(
        scope,
        id,
        metadata=ApiObjectMetadata(
            name=f"{source.name}-restore-drill",
            namespace=source.namespace,
            annotations={"description": f"Throwaway restore drill of {source.namespace}/{source.name}; delete after."},
        ),
        spec=ClusterSpec(
            instances=1,
            image_name=cluster.POSTGRES_IMAGE,
            storage=ClusterSpecStorage(storage_class=piraeus_storage.SSD_LOCAL_DELETE, size=size),
            affinity=cluster.OVH_PIRAEUS_SSD.affinity,
            bootstrap=ClusterSpecBootstrap(
                recovery=ClusterSpecBootstrapRecovery(source=_SOURCE, database=database, owner=owner)
            ),
            external_clusters=[
                ClusterSpecExternalClusters(
                    name=_SOURCE,
                    plugin=ClusterSpecExternalClustersPlugin(
                        name=cluster.BARMAN_PLUGIN,
                        parameters={"barmanObjectName": source.name, "serverName": source.name},
                    ),
                )
            ],
        ),
    )


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--namespace", required=True, help="The source Cluster's namespace.")
    parser.add_argument("--source", required=True, help="The source Cluster's name.")
    parser.add_argument("--database", required=True, help="The source's application database.")
    parser.add_argument("--owner", required=True, help="The role owning that database.")
    parser.add_argument("--size", required=True, help="Volume size; at least the source's (e.g. 2Gi).")
    args = parser.parse_args()
    chart = Chart(App(), "restore-drill")
    restore_drill(
        chart,
        "cluster",
        source=cluster.PostgresRef.generated(name=args.source, namespace=args.namespace),
        database=args.database,
        owner=args.owner,
        size=args.size,
    )
    print(yaml.safe_dump_all(chart.to_json(), sort_keys=False), end="")


if __name__ == "__main__":
    main()
