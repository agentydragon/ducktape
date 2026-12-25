"""Basalt on Wyrm2 and retained storage in the original ollama namespace."""

from __future__ import annotations

from cdk8s import App, Chart
from cdk8s_plus_34 import k8s
from constructs import Construct
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy, KustomizationSpecHealthChecks

from cluster.cdk8s import namespaces, piraeus_storage
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.inference import basalt, gpu
from cluster.cdk8s.inference.backend import NAMESPACE
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.volume_claim import volume_claim

OUTPUT_DIR = f"{GENERATED_ROOT}/ollama"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/ollama/image-pins"


def _ollama_claims(scope: Construct) -> None:
    volume_claim(
        scope,
        "piraeus-models",
        name="models",
        namespace=NAMESPACE,
        storage_class=piraeus_storage.HDD_LOCAL,
        size="200Gi",
    )
    volume_claim(
        scope,
        "piraeus-ssd-models",
        name="qwen38-iq4",
        namespace=NAMESPACE,
        storage_class=piraeus_storage.SSD_LOCAL,
        size="100Gi",
    )


def _tabby_claims(scope: Construct) -> None:
    root = gpu.MODELS_ROOT
    gpu.local_claim(scope, f"{root}/qwen38-exl3-268", "tabbyapi-flash-next", "100Gi")
    gpu.local_claim(scope, f"{root}/tabbyapi-checkpoints/qwen38-exl3-318", "tabbyapi-flash-next-318", "100Gi")
    gpu.local_claim(scope, f"{root}/qwen38-exl3-250-abliterated", "tabbyapi-flash-next-abliterated", "61Gi")
    gpu.local_claim(scope, f"{root}/tabbyapi-checkpoints/qwen4-exl3-513", "tabbyapi-qwen4-513", "43Gi")
    gpu.local_claim(scope, "/games/tabbyapi-prefix-cache", "tabbyapi-prefix-cache", "16Gi")


def _namespace_reader(scope: Construct) -> None:
    k8s.KubeRole(
        scope,
        "reader",
        metadata=k8s.ObjectMeta(name="reader", namespace=NAMESPACE),
        rules=[
            k8s.PolicyRule(
                api_groups=[""],
                resources=["pods", "pods/log", "pods/portforward", "services", "configmaps", "events"],
                verbs=["get", "list", "watch", "create"],
            ),
            k8s.PolicyRule(
                api_groups=["infra.contrib.fluxcd.io"], resources=["terraforms"], verbs=["get", "list", "watch"]
            ),
        ],
    )
    k8s.KubeRoleBinding(
        scope,
        "reader-binding",
        metadata=k8s.ObjectMeta(name="claude-ollama-reader", namespace=NAMESPACE),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="Role", name="reader"),
        subjects=[
            k8s.Subject(kind="ServiceAccount", name="default", namespace="claude-sandbox"),
            k8s.Subject(
                kind="Group", name="oidc-ksbx-groups:kubectl-sandbox-users", api_group="rbac.authorization.k8s.io"
            ),
        ],
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAMESPACE, disable_resource_name_hashes=True)
    # VPA recommendations at idle can severely underestimate memory after loading a model.
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.RECOMMEND)
    # Keep the existing PVCs bound. Flux prunes objects removed from this chart.
    _ollama_claims(chart)
    _namespace_reader(chart)
    _tabby_claims(chart)
    basalt.add_basalt(chart)
    return chart


def inference(
    chart: Chart, directory: RenderedDirectory, kyverno: Kustomization, monitoring_crds: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAMESPACE,
        directory,
        wait=None,
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        timeout="10m",
        health_checks=[
            KustomizationSpecHealthChecks(
                api_version="apps/v1", kind="Deployment", name=basalt.SERVICE.name, namespace=NAMESPACE
            )
        ],
        depends_on=flux_kustomization_depends_on_many(
            # Kyverno admits Deployments and Namespaces. Basalt also needs the PodMonitor CRD.
            kyverno,
            monitoring_crds,
        ),
    )
