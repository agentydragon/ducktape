"""Flux Kustomizations for the cluster/parked slice."""

from __future__ import annotations

from cdk8s import Chart
from source_watcher_crds.io.fluxcd.extensions.source import ArtifactGeneratorSpecArtifacts

from cluster.cdk8s.flux import Kustomization, flux_kustomization, flux_kustomization_depends_on_many


def sdr(
    chart: Chart, artifact: ArtifactGeneratorSpecArtifacts, external_secrets_operator: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        "sdr",
        artifact,
        # Temporarily disabled until the radio is set up again after relocation.
        suspend=True,
        timeout="5m",
        depends_on=flux_kustomization_depends_on_many(external_secrets_operator),
    )
