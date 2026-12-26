"""Authentik's CNPG Postgres, rendered into `cluster/k8s/authentik/db`, whose manifest the
`authentik` Kustomization lists."""

from __future__ import annotations

from pathlib import Path

from cdk8s import App, Chart

from cluster.cdk8s import node_scheduling
from cluster.cdk8s.cnpg import cluster
from cluster.cdk8s.generation import write_charts
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.secret_ref import SecretRef

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/authentik/db"
NAMESPACE = "authentik"
# Existing replicas have node-local claims and cannot move; Authentik's server selects the
# same OVH zone to stay beside all database members.
PLACEMENT = node_scheduling.HIL_OVH
DATABASE = "authentik"
POSTGRES = cluster.PostgresRef(
    name="authentik-db-ovh",
    namespace=NAMESPACE,
    # The credentials CNPG generated for the retired `authentik-db`, which this cluster was
    # cloned from; the role's password came with the clone.
    app_secret=SecretRef(namespace=NAMESPACE, name="authentik-db-app"),
)


def chart(app: App) -> Chart:
    chart = Chart(app, POSTGRES.name, disable_resource_name_hashes=True)
    cluster.cluster(
        chart,
        "cluster",
        ref=POSTGRES,
        profile=cluster.OVH_PIRAEUS_SSD,
        size="8Gi",
        resize_in_use_volumes=False,
        # The cluster was created by pg_basebackup from the retired authentik-db, so this
        # stanza never initializes anything. It names the application database and role
        # CNPG uses: the metrics exporter runs its default queries against the database,
        # and CNPG keeps the role's password in sync with the Secret Authentik also
        # authenticates with. Without it CNPG defaults to `app`, which does not exist here.
        initdb=cluster.same_owner_initdb(DATABASE, secret=POSTGRES.app_secret),
        # The plugin sidecar archives WAL continuously and provides physical base
        # backups to the Authentik-specific SeaweedFS ObjectStore (authentik/db-backups).
        wal_archive=True,
    )
    cluster.goldilocks_cnpg_access(chart, namespace=POSTGRES.namespace)
    return chart


def write_manifests(root: Path) -> None:
    write_charts(root, OUTPUT_DIR, chart)
