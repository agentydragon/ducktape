"""The `grafana` HelmRepository that loki, mimir, tempo and alloy install from."""

from __future__ import annotations

from cdk8s import App, Chart
from flux_helm.io.fluxcd.toolkit.helm import HelmReleaseSpecChartSpecSourceRef

from cluster.cdk8s.helm import ChartPin, helm_repository_source_ref, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

OUTPUT_DIR = f"{GENERATED_ROOT}/monitoring/grafana-helmrepository"
_NAME = "grafana"
_NAMESPACE = "flux-system"
_URL = "https://grafana.github.io/helm-charts"
# The releases installing from this repository live in other charts.
SOURCE_REF = helm_repository_source_ref(_NAME, _NAMESPACE)


def source_ref_for(pin: ChartPin) -> HelmReleaseSpecChartSpecSourceRef:
    """`SOURCE_REF`, for a release with a pinned chart. Raises when `pin` names a different repository."""
    if pin.repository != _URL:
        raise ValueError(f"{pin.chart=} is not served by {_NAME}: {pin.repository=}")
    return SOURCE_REF


def chart(app: App) -> Chart:
    chart = Chart(app, "helmrepository", disable_resource_name_hashes=True)
    https_helm_repository(chart, _NAME, _NAMESPACE, url=_URL, interval="12h")
    return chart
