"""The Altinity ClickHouse operator: the clickhouse Namespace, the chart's HelmRepository
and the HelmRelease that installs it, scoped to that one namespace.

`operator-values.sops.yaml`, hand-written beside this generator, carries the
chart values that must stay encrypted; the HelmRelease reads it through `valuesFrom`.
"""

from __future__ import annotations

import yaml
from cdk8s import App, Chart
from flux_helm.io.fluxcd.toolkit.helm import (
    HelmReleaseSpecDriftDetection,
    HelmReleaseSpecDriftDetectionMode,
    HelmReleaseSpecPostRenderers,
    HelmReleaseSpecPostRenderersKustomize,
    HelmReleaseSpecPostRenderersKustomizePatches,
    HelmReleaseSpecValuesFrom,
    HelmReleaseSpecValuesFromKind,
)
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import namespaces
from cluster.cdk8s.clickhouse.client import NAMESPACE
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on
from cluster.cdk8s.helm import ChartPin, helm_release, oci_helm_repository
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.vpa_policy import ContainerPolicy

NAME = "clickhouse-operator"
_CHART_NAME = "altinity-clickhouse-operator"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/clickhouse/operator"
VALUES_SECRET_FILE = "cluster/cdk8s/clickhouse/operator-values.sops.yaml"
_RESTRICTED_CONTAINER = {
    "allowPrivilegeEscalation": False,
    "capabilities": {"drop": ["ALL"]},
    "runAsNonRoot": True,
    "seccompProfile": {"type": "RuntimeDefault"},
}
_KUBECTL_UID = 65532
_OPERATOR_REQUESTS = {"cpu": "50m", "memory": "128Mi"}


def _values() -> dict[str, object]:
    return {
        "watchNamespaces": [NAMESPACE],
        "rbac": {"namespaceScoped": True},
        "crdHook": {
            # The chart invokes /bin/sh in this image; the official kubectl image is distroless.
            "image": {
                "repository": "bitnamilegacy/kubectl",
                "tag": "1.33.4@sha256:ed0b31a0508da84ee655c5c6e01bd3897fc56ad6cf69debb27fa1893a06d2246",
            },
            "resources": {"requests": {"cpu": "25m", "memory": "32Mi"}, "limits": {"cpu": "200m", "memory": "128Mi"}},
            "podSecurityContext": {
                "runAsNonRoot": True,
                "runAsUser": _KUBECTL_UID,
                "seccompProfile": {"type": "RuntimeDefault"},
            },
            "containerSecurityContext": {**_RESTRICTED_CONTAINER, "runAsUser": _KUBECTL_UID},
        },
        "operator": {
            "resources": {"requests": _OPERATOR_REQUESTS, "limits": {"cpu": "500m", "memory": "512Mi"}},
            "containerSecurityContext": _RESTRICTED_CONTAINER,
        },
        "metrics": {
            "enabled": True,
            "resources": {"requests": {"cpu": "25m", "memory": "64Mi"}, "limits": {"cpu": "200m", "memory": "256Mi"}},
            "containerSecurityContext": _RESTRICTED_CONTAINER,
        },
        # Altinity images declare USER nobody; use its numeric UID for runAsNonRoot validation.
        "podSecurityContext": {"runAsNonRoot": True, "runAsUser": 65534, "seccompProfile": {"type": "RuntimeDefault"}},
        "serviceMonitor": {"enabled": True},
    }


def namespace_chart(app: App) -> Chart:
    chart = Chart(app, "namespace", disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAMESPACE,
        # ClickHouse and Keeper have topology-aware, capacity-planned requests.
        # VPA admission raised ClickHouse from 500m to 1554m, which made its
        # local-PV-pinned replica unschedulable. Keep recommendations visible in
        # Goldilocks without mutating operator-managed Pods.
        vpa=Vpa.RECOMMEND,
        labels={
            "pod-security.kubernetes.io/enforce": "baseline",
            "pod-security.kubernetes.io/audit": "restricted",
            "pod-security.kubernetes.io/warn": "restricted",
        },
    )
    return chart


_CHART = ChartPin(
    repository="oci://ghcr.io/altinity/clickhouse-operator-helm-chart",
    chart="altinity-clickhouse-operator",
    version="0.27.4",
)


def helmrelease_chart(app: App) -> Chart:
    chart = Chart(app, "helmrelease", disable_resource_name_hashes=True)
    annotations = namespaces.initial_request_annotations(
        ContainerPolicy.memory_requests_only(
            "metrics-exporter", cpu_request="25m", memory_floor="96Mi", memory_limit="128Mi"
        ),
        # Preserve startup reservations and the runtime limits. The operator
        # previously OOMKilled at 512Mi, so a larger request alone cannot prevent recurrence.
        ContainerPolicy.cpu_and_memory_requests_only(
            _CHART_NAME, cpu_floor=_OPERATOR_REQUESTS["cpu"], memory_floor=_OPERATOR_REQUESTS["memory"]
        ),
    )
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=oci_helm_repository(chart, _CHART_NAME, "flux-system", url=_CHART.repository),
        chart=_CHART.chart,
        version=_CHART.version,
        interval="30m",
        chart_interval="12h",
        timeout="10m",
        drift_detection=HelmReleaseSpecDriftDetection(mode=HelmReleaseSpecDriftDetectionMode.ENABLED),
        values_from=[
            HelmReleaseSpecValuesFrom(
                # operator-values.sops.yaml
                kind=HelmReleaseSpecValuesFromKind.SECRET,
                name="clickhouse-operator-values",
                values_key="values.yaml",
            )
        ],
        values=_values(),
        # The chart only exposes common and Pod annotations. Goldilocks reads
        # the Deployment metadata, so keep these annotations scoped to that object.
        post_renderers=[
            HelmReleaseSpecPostRenderers(
                kustomize=HelmReleaseSpecPostRenderersKustomize(
                    patches=[
                        HelmReleaseSpecPostRenderersKustomizePatches(
                            patch=yaml.safe_dump(
                                {
                                    "apiVersion": "apps/v1",
                                    "kind": "Deployment",
                                    "metadata": {
                                        "name": f"{NAME}-{_CHART_NAME}",
                                        "namespace": NAMESPACE,
                                        "annotations": {key: str(value) for key, value in annotations.items()},
                                    },
                                },
                                sort_keys=False,
                            )
                        )
                    ]
                )
            )
        ],
    )
    return chart


def clickhouse_operator(chart: Chart, directory: RenderedDirectory, monitoring_crds: Kustomization) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        timeout="10m",
        # The chart enables ServiceMonitor resources.
        depends_on=[flux_kustomization_depends_on(monitoring_crds)],
    )
