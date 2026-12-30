"""The plaid-mcp Flux component and its owned manifest directory."""

from functools import partial
from pathlib import Path

from cdk8s import Chart
from source_watcher_crds.io.fluxcd.extensions.source import ArtifactGeneratorSpecArtifacts

from cluster.cdk8s import generation, image_pins
from cluster.cdk8s.dashboard import app as dashboard
from cluster.cdk8s.flux import (
    ConfigMapArgs,
    Kustomization,
    RenderedDirectory,
    flux_kustomization,
    flux_kustomization_depends_on_many,
)
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.plaid_mcp import app, db

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/agents/plaid-mcp"
_CLIENT_CREDENTIALS_FILE = "cluster/cdk8s/plaid_mcp/plaid-client-credentials.sops.yaml"
_NAMESPACE = db.NAMESPACE


def write_directory(root: Path, artifact: ArtifactGeneratorSpecArtifacts) -> RenderedDirectory:
    image_pins.write_component(root, f"{OUTPUT_DIR}/image-pins", "plaid-mcp-server", "plaid-mcp-sync", "plaid-spend")
    return generation.write_directory(
        root,
        artifact,
        partial(generation.namespace_chart, name=_NAMESPACE, vpa=Vpa.RECOMMEND),
        app.chart,
        db.chart,
        dashboard.chart,
        siblings=[generation.copy_source_file(root, OUTPUT_DIR, _CLIENT_CREDENTIALS_FILE)],
        components=["image-pins"],
        config_map_generator=[
            ConfigMapArgs(
                name=db.SQL_CONFIG_MAP,
                namespace=_NAMESPACE,
                files=[generation.copy_source_file(root, OUTPUT_DIR, f"cluster/cdk8s/plaid_mcp/{db.SQL_FILE}")],
            ),
            dashboard.QUOTA_CONFIG,
        ],
    )


def plaid_mcp(
    chart: Chart,
    directory: RenderedDirectory,
    cnpg: Kustomization,
    external_secrets_operator: Kustomization,
    authentik: Kustomization,
    seaweedfs_operator: Kustomization,
    monitoring_crds: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        chart,
        "plaid-mcp",
        directory,
        timeout="10m",
        # Web OIDC credentials are supplied by an ExternalSecret and required by
        # the pods at startup; wait=True tracks their readiness. Unrelated
        # Authentik Terraform projects must not block app image/config updates.
        # Finance spend policy reconciles independently; its Secret copy and
        # workload become ready once that configuration arrives.
        depends_on=flux_kustomization_depends_on_many(
            cnpg, external_secrets_operator, authentik, seaweedfs_operator, monitoring_crds
        ),
    )
