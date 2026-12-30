"""The console's CNPG Postgres: Operator and Agent identity, and Operator login flows.

This shares the `haku-console` Kustomization with the migration Job and the console
workloads that read the `<cluster>-app` Secret CNPG mints, so nothing orders them behind
it; they retry until the Cluster accepts connections.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata
from constructs import Construct

from cluster.cdk8s.cnpg import backup, cluster

NAMESPACE = "haku-console"
POSTGRES = cluster.PostgresRef.generated(name="haku-console-db", namespace=NAMESPACE)
DATABASE = "approval_store"


class Db(Construct):
    """The Cluster and the `approval_store` Database it adopts."""

    def __init__(self, scope: Construct, id: str) -> None:
        super().__init__(scope, id)
        postgres = cluster.cluster(
            self,
            "cluster",
            ref=POSTGRES,
            # CNPG owns the data PVCs through this object, so a prune loses them and leaves
            # only a restore from backup. The annotation exempts it whichever
            # Kustomization's inventory lists it (cluster/cdk8s/AGENTS.md) -- including
            # while ownership moves between them. Removing this Cluster is a deliberate
            # `kubectl delete`, never a manifest edit.
            annotations={"kustomize.toolkit.fluxcd.io/prune": "disabled"},
            profile=cluster.OVH_PIRAEUS_SSD,
            size="3Gi",
            resize_in_use_volumes=False,
            initdb=cluster.same_owner_initdb(DATABASE),
            wal_archive=True,
        )
        cluster.goldilocks_cnpg_access(self, namespace=POSTGRES.namespace)
        backup.CnpgBackup(self, "db-backup", ref=POSTGRES, retention="7d")
        # This Database adopts the one created by `bootstrap.initdb`, hence `retain`: with
        # `delete`, dropping this object would drop the console's whole database.
        cluster.Database(
            self,
            "database",
            metadata=ApiObjectMetadata(name=f"{POSTGRES.name}-approval-store", namespace=NAMESPACE),
            cluster=postgres,
            name=DATABASE,
            owner=DATABASE,
        )
