"""Keep only browser and capture volumes while Flux prunes the old providers."""

from cdk8s import App, Chart
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import piraeus_storage
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.volume_claim import volume_claim

NAMESPACE = "platform-sessions"
NAME = "platform-sessions-remote"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    for instance in (
        "openai",
        "openai-alt",
        "anthropic",
        "chatgpt",
        "blueshield",
        "quest-scheduler",
        "myquest",
        "myquest-canary",
        "thrive",
    ):
        name = f"platform-sessions-{instance}"
        for suffix, storage, size in (
            ("piraeus", piraeus_storage.SSD_REPLICATED, "1Gi"),
            ("captures", piraeus_storage.HDD_LOCAL, "20Gi"),
        ):
            volume_claim(
                chart,
                f"{name}-{suffix}",
                name=f"{name}-{suffix}",
                namespace=NAMESPACE,
                storage_class=storage,
                size=size,
                annotations={"kustomize.toolkit.fluxcd.io/prune": "disabled"},
            )
    return chart


def platform_sessions_remote(
    chart: Chart, directory: RenderedDirectory, legacy: Kustomization, piraeus: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        description="Retired provider profiles and capture volumes.",
        suspend=False,
        wait=False,
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(legacy, piraeus),
    )
