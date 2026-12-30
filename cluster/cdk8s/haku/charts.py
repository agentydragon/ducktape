"""The console resource chart -- database, schema migration, and the console itself --
shared by manifest generation and tests (synthesized in memory via `cdk8s.Testing`).

One Kustomization applies all three with no ordering between them, so the migration Job
retries until its preconditions hold (migration.py).
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import App, Chart
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import image_pins, namespaces
from cluster.cdk8s.cnpg.health import database_health
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.haku import console
from cluster.cdk8s.haku.console import Console
from cluster.cdk8s.haku.database import NAMESPACE, Db
from cluster.cdk8s.haku.migration import Migration
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa

NAME = console.NAME
PATH = f"{HAND_WRITTEN_ROOT}/haku/console"
# Long enough for the slowest cold path -- CNPG bootstrapping a fresh two-instance Cluster,
# then the migration converging on its retries behind it.
TIMEOUT = "20m"

SOPS_FILES = (
    # Not read by the console: agentplane-staging copies it with ESO, and its Action Service
    # links GitHub with it (console.md).
    "cluster/cdk8s/haku/haku-console-github-mcp-client-credentials.sops.yaml",
    "cluster/cdk8s/haku/routine-launch-token.sops.yaml",
)
# Hand-written in `PATH`, because Flux image automation rewrites their tags.
IMAGE_METADATA_FILES = ("static-metadata.yaml", "image-metadata.yaml")


def console_chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    # The Haku console's own trusted namespace -- deliberately NOT haku-sandbox.
    # The console is reviewed/released ducktape code, so it sits OUTSIDE Haku's
    # RBAC (no `haku` RoleBinding here) and OUTSIDE haku-sandbox's egress fence
    # (the fence's CiliumClusterwideNetworkPolicy keys on the haku-sandbox
    # namespace; this one gets ordinary egress). That is the confidentiality boundary
    # letting the console hold secrets Haku may not read, e.g. the Claude Code web
    # session bearer.
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.AUTO, labels={"name": NAMESPACE})
    Db(chart, "db")
    Migration(chart, "migration")
    Console(chart, "console")
    return chart


def write_image_metadata(root: Path) -> list[str]:
    """Write the ConfigMaps that tell the console which images it runs; return their file names.

    Image automation sets each tag in the same commit as image-pins/, so the pods a release rolls
    out read the tag they were built from. They report the desired state: a static endpoint may
    still be rolling to the tag shown.
    """
    image_pins.write_yaml(
        root / PATH / "static-metadata.yaml",
        {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
                "name": console.STATIC_METADATA_CONFIG_MAP,
                "namespace": NAMESPACE,
                # The API reads the projected file, so a static-only release does not restart it.
                "annotations": {"reloader.stakater.com/ignore": "true"},
            },
            "data": {console.IMAGE_TAG_KEY: image_pins.tag("haku-console-static")},
        },
    )
    image_pins.write_yaml(
        root / PATH / "image-metadata.yaml",
        {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": console.IMAGE_METADATA_CONFIG_MAP, "namespace": NAMESPACE},
            "data": {console.IMAGE_TAG_KEY: image_pins.tag("haku-console")},
        },
    )
    return ["static-metadata.yaml", "image-metadata.yaml"]


def haku_console(
    flux_chart: Chart,
    directory: RenderedDirectory,
    cnpg: Kustomization,
    external_secrets_operator: Kustomization,
    monitoring_crds: Kustomization,
    seaweedfs_operator: Kustomization,
    cert_manager_environment: Kustomization,
) -> Kustomization:
    """Build the Flux graph node from its predecessor nodes."""
    return flux_kustomization(
        flux_chart,
        NAME,
        directory,
        timeout=TIMEOUT,
        # This one Kustomization owns the CNPG Cluster's PVCs; pruning on deletion
        # would take the console's approval ledger with them.
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        # Nothing downstream reconciles until CNPG accepts connections.
        health_check_exprs=[database_health()],
        depends_on=flux_kustomization_depends_on_many(
            # The Cluster CRD and CNPG's failurePolicy: Fail webhook.
            cnpg,
            external_secrets_operator,
            # The ServiceMonitor CRD.
            monitoring_crds,
            seaweedfs_operator,
            cert_manager_environment,
        ),
    )
