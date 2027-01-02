"""Goldilocks, which turns VPA recommendations into a dashboard, and the NetworkPolicy that
admits only the Authentik proxy outpost to that dashboard."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import IApiResource, Role, RoleBinding, RolePolicyRule, ServiceAccount, k8s

from cluster.cdk8s import namespaces, vpa
from cluster.cdk8s.helm import RETRY_FAILED_INSTALL, ChartPin, helm_release
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import Vpa

NAME = "goldilocks"
NAMESPACE = "goldilocks"
OUTPUT_DIR = f"{GENERATED_ROOT}/goldilocks"


def grant_owner_discovery(chart: Chart, namespace: str, resources: list[IApiResource]) -> None:
    """Goldilocks lists each owner kind while walking from a pod to its top-level controller."""
    name = f"{NAME}-controller"
    metadata = ApiObjectMetadata(name=name, namespace=namespace)
    role = Role(
        chart, "goldilocks-role", metadata=metadata, rules=[RolePolicyRule(verbs=["list"], resources=resources)]
    )
    RoleBinding(chart, "goldilocks-binding", metadata=metadata, role=role).add_subjects(
        ServiceAccount.from_service_account_name(chart, "goldilocks", name, namespace_name=NAMESPACE)
    )


_CHART = ChartPin(repository="https://charts.fairwinds.com/stable", chart="goldilocks", version="11.3.3")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.AUTO)
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=vpa.repository_source_ref(_CHART),
        chart=_CHART.chart,
        version=_CHART.version,
        interval="30m",
        chart_interval="12h",
        install=RETRY_FAILED_INSTALL,
        values={
            "vpa": {"enabled": False},
            "controller": {
                # Manages a namespace unless it is labeled `enabled: "false"`, so `namespaces.namespace`
                # labels an update mode alone.
                "flags": {"on-by-default": "true"},
                "resources": {
                    "requests": {"cpu": "25m", "memory": "256Mi"},
                    "limits": {"cpu": "200m", "memory": "512Mi"},
                },
            },
            "dashboard": {
                "enabled": True,
                "replicaCount": 1,
                "resources": {
                    "requests": {"cpu": "25m", "memory": "128Mi"},
                    "limits": {"cpu": "200m", "memory": "256Mi"},
                },
            },
        },
    )
    k8s.KubeNetworkPolicy(
        chart,
        "dashboard-ingress",
        metadata=k8s.ObjectMeta(name="dashboard-ingress", namespace=NAMESPACE),
        spec=k8s.NetworkPolicySpec(
            pod_selector=k8s.LabelSelector(
                match_labels={"app.kubernetes.io/name": NAME, "app.kubernetes.io/component": "dashboard"}
            ),
            policy_types=["Ingress"],
            ingress=[
                k8s.NetworkPolicyIngressRule(
                    from_=[
                        k8s.NetworkPolicyPeer(
                            namespace_selector=k8s.LabelSelector(
                                match_labels={"kubernetes.io/metadata.name": "authentik"}
                            ),
                            pod_selector=k8s.LabelSelector(
                                match_labels={
                                    "app.kubernetes.io/component": "server",
                                    "app.kubernetes.io/name": "authentik",
                                }
                            ),
                        )
                    ],
                    ports=[k8s.NetworkPolicyPort(port=k8s.IntOrString.from_number(8080), protocol="TCP")],
                )
            ],
        ),
    )
    return chart
