"""The Talos Cloud Controller Manager's HelmRepository and HelmRelease.

Chart, version and values come from `cluster/terraform/main/talos-ccm-release.yaml`, which
`talos-ccm.tf` also renders as the bootstrap inline manifest: Flux takes over the same release.
"""

from __future__ import annotations

from typing import Any

import yaml
from cdk8s import App, Chart
from python.runfiles import Runfiles

from cluster.cdk8s.helm import RETRY_FAILED_INSTALL, helm_release, helm_repository_source_ref, oci_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

NAME = "talos-cloud-controller-manager"
NAMESPACE = "kube-system"
OUTPUT_DIR = f"{GENERATED_ROOT}/talos-cloud-controller-manager"
_REPOSITORY = "siderolabs"


def load_release() -> dict[str, Any]:
    """The release both installers read: `chart`, `repository`, `version` and `values`."""
    path = Runfiles.CreateOrRaise().root() / "ducktape/cluster/terraform/main/talos-ccm-release.yaml"
    release: dict[str, Any] = yaml.safe_load(path.read_text())
    return release


def chart(app: App) -> Chart:
    release = load_release()
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    oci_helm_repository(chart, _REPOSITORY, NAMESPACE, url=release["repository"])
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=helm_repository_source_ref(_REPOSITORY, NAMESPACE),
        chart=release["chart"],
        version=release["version"],
        interval="15m",
        install=RETRY_FAILED_INSTALL,
        values=release["values"],
    )
    return chart
