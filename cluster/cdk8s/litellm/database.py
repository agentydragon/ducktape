"""LiteLLM's virtual-key/spend database (Prisma-managed schema; LiteLLM migrates it on
startup), owned by the `litellm` Kustomization.

OVH-HA profile per docs/cnpg_conventions.md: LiteLLM must keep serving external-provider
models (Anthropic and Gemini) during a home outage, so its DB lives on the always-on OVH
nodes. The litellm Deployment deliberately floats (prefers proxmox, allows OVH); DB
traffic is light (key lookups + spend writes), so the possible cross-site hop is
acceptable.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import App, Chart

from cluster.cdk8s.cnpg import backup, cluster
from cluster.cdk8s.generation import write_app
from cluster.cdk8s.litellm.endpoint import NAMESPACE
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/litellm/db"
DATABASE = cluster.PostgresRef.generated(name="litellm-db", namespace=NAMESPACE)


def _chart(app: App) -> Chart:
    chart = Chart(app, DATABASE.name, disable_resource_name_hashes=True)
    cluster.cluster(
        chart,
        "cluster",
        ref=DATABASE,
        profile=cluster.OVH_PIRAEUS_SSD,
        size="20Gi",
        resize_in_use_volumes=False,
        initdb=cluster.same_owner_initdb("litellm"),
        wal_archive=True,
    )
    cluster.goldilocks_cnpg_access(chart, namespace=DATABASE.namespace)
    backup.CnpgBackup(chart, "db-backup", ref=DATABASE, retention="3d")
    return chart


def write_manifests(root: Path) -> Chart:
    app = App()
    chart = _chart(app)
    write_app(root, OUTPUT_DIR, app)
    return chart
