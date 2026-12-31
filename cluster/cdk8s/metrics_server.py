"""metrics-server in kube-system, from its HelmRepository in flux-system."""

from __future__ import annotations

from cdk8s import App, Chart

from cluster.cdk8s import node_scheduling
from cluster.cdk8s.helm import RETRY_FAILED_INSTALL, ChartPin, helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import VPA_UPDATE_MODE_LABEL, Vpa

NAME = "metrics-server"
NAMESPACE = "kube-system"
OUTPUT_DIR = f"{GENERATED_ROOT}/metrics-server"


_CHART = ChartPin(
    repository="https://kubernetes-sigs.github.io/metrics-server/", chart="metrics-server", version="3.14.0"
)


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=https_helm_repository(chart, NAME, "flux-system", url=_CHART.repository),
        chart=_CHART.chart,
        version=_CHART.version,
        interval="30m",
        chart_interval="12h",
        install=RETRY_FAILED_INSTALL,
        values={
            # Inherit the kube-system VPA resource policy, which scales requests and limits together.
            "deploymentAnnotations": {VPA_UPDATE_MODE_LABEL: Vpa.AUTO},
            "replicas": 2,
            "podDisruptionBudget": {"enabled": True, "minAvailable": 1},
            "affinity": node_scheduling.one_per_host(
                {"app.kubernetes.io/instance": NAME, "app.kubernetes.io/name": NAME}
            ),
            "args": [
                "--kubelet-insecure-tls",
                "--kubelet-preferred-address-types=InternalIP,ExternalIP,Hostname",
                # The roaming node controller labels only offline laptops. Keep scraping unlabeled nodes.
                "--node-selector=roaming.allegedly.works/offline!=true",
            ],
            "resources": {"limits": {"cpu": "100m", "memory": "128Mi"}, "requests": {"cpu": "10m", "memory": "32Mi"}},
        },
    )
    return chart
