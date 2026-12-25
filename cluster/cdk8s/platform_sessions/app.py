"""Retain the old namespaces and claims while Flux prunes the session gateway."""

from cdk8s import App, Chart
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import namespaces, piraeus_storage
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.volume_claim import volume_claim

NAME = "platform-sessions"
NAMESPACE = NAME
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"


def _claim(chart: Chart, name: str, namespace: str) -> None:
    volume_claim(
        chart, f"claim-{namespace}", name=name, namespace=namespace, storage_class=piraeus_storage.SSD_LOCAL, size="1Gi"
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.RECOMMEND)
    namespaces.namespace(chart, "retired-namespace", name="openai-platform-session", vpa=Vpa.DISABLED)
    _claim(chart, NAME, NAMESPACE)
    _claim(chart, "openai-platform-session", "openai-platform-session")
    return chart


def platform_sessions(
    flux_chart: Chart,
    directory: RenderedDirectory,
    external_secrets_operator: Kustomization,
    monitoring_crds: Kustomization,
    flux_image_automation: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        flux_chart,
        NAME,
        directory,
        description="Preserve retired session storage while pruning services.",
        suspend=False,
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(
            external_secrets_operator, monitoring_crds, flux_image_automation
        ),
    )
