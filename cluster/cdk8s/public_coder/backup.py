"""The public-coder-agent state backup: a `ResticBackup` into its own SeaweedFS bucket. The
SOPS-encrypted Restic password beside the output stays hand-written.

Retired: rendered into the parked tree, which nothing applies. The physical bucket, its IAM
identity and key were all `Retain`ed, so the Restic repository survives in SeaweedFS.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import App, Chart

from cluster.cdk8s.generation import write_charts
from cluster.cdk8s.manifest_roots import PARKED_ROOT
from cluster.cdk8s.public_coder.egress import NAMESPACE
from cluster.cdk8s.restic_backup import ResticBackup
from cluster.cdk8s.seaweedfs import s3

NAME = "public-coder-agent-backup"
OUTPUT_DIR = f"{PARKED_ROOT}/public-coder-agent/backup"
_BUCKET_NAME = "public-coder-agent-backups"
_S3_CREDENTIALS_SECRET_NAME = "public-coder-agent-seaweedfs-credentials"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    s3.PrivateBucket(
        chart,
        "storage",
        name=_BUCKET_NAME,
        tenant=NAMESPACE,
        adopt_existing=True,
        description="Public Coder's tenant-local SeaweedFS backup bucket.",
        secret_name=_S3_CREDENTIALS_SECRET_NAME,
    )
    # The worker-local OpenClaw state. Run and retain a restore drill before treating these
    # snapshots as a replacement for the old PVC/rescue archive.
    ResticBackup(
        chart,
        "backup",
        namespace=NAMESPACE,
        name="public-coder-agent-state-v2-restic",
        repository="public-coder-agent-state-v2-restic",
        source_pvc="public-coder-agent-state-v2",
        bucket=_BUCKET_NAME,
        s3_credentials=_S3_CREDENTIALS_SECRET_NAME,
        # 09:17 UTC is 02:17 PDT / 01:17 PST; run away from normal interactive use.
        schedule="17 09 * * *",
        cache_storage_class_name="local-path-ovh-hdd",
        # No mover affinity: the Direct mover mounts the already-bound state PVC, so its PV's
        # node affinity places the mover and its WaitForFirstConsumer cache on ovh-ns102453.
        # Parked with the paused app: the state PVC holds 10M files there, and each run rescans
        # all of them.
        paused=True,
    )
    return chart


def write_manifests(root: Path) -> None:
    write_charts(root, OUTPUT_DIR, chart, manifest_name="backup.k8s.yaml")
