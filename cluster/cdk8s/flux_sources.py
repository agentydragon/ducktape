"""The upstream GitRepositories whose manifests Flux Kustomizations apply directly: the
CRDs of external-secrets, the Prometheus Operator, the CSI external-snapshotter and
sshpiper.

`cluster/k8s/flux/sources` is applied by the bootstrap `flux-system` Kustomization, not by
a node in the generated Flux chart.
"""

from __future__ import annotations

import textwrap
from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart
from flux_gitrepository_crds.io.fluxcd.toolkit.source import GitRepository, GitRepositorySpec, GitRepositorySpecRef

from cluster.cdk8s.flux import NAMESPACE, Kustomization, flux_kustomization
from cluster.cdk8s.generation import write_app
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/flux/sources"
SNAPSHOTTER_VERSION = "v8.7.1"


def _source(
    chart: Chart, name: str, *, url: str, tag: str, ignore: str | None = None, description: str | None = None
) -> GitRepository:
    return GitRepository(
        chart,
        name,
        metadata=ApiObjectMetadata(
            name=name, namespace=NAMESPACE, annotations={"description": description} if description else None
        ),
        spec=GitRepositorySpec(interval="1h", url=url, ref=GitRepositorySpecRef(tag=tag), ignore=ignore),
    )


class Sources:
    """Upstream repositories applied at bootstrap and referenced in the Flux graph."""

    def __init__(self, chart: Chart):
        self.external_secrets = _source(
            chart,
            "external-secrets-source",
            url="https://github.com/external-secrets/external-secrets.git",
            tag="v2.15.0",
        )
        self.prometheus_operator = _source(
            chart,
            "prometheus-operator-source",
            url="https://github.com/prometheus-operator/prometheus-operator.git",
            tag="v0.95.2",
            description="Prometheus Operator CRDs, split out of the kube-prometheus-stack HelmRelease so a "
            "ServiceMonitor's dependency is the CRD and not Prometheus being healthy. The tag tracks "
            "kube-prometheus-stack's appVersion - bump both together.",
        )
        self.snapshotter = _source(
            chart,
            "external-snapshotter-source",
            url="https://github.com/kubernetes-csi/external-snapshotter.git",
            tag=SNAPSHOTTER_VERSION,
        )
        self.sshpiper = _source(
            chart,
            "sshpiper-source",
            url="https://github.com/tg123/sshpiper.git",
            tag="v1.6.2",
            # Keep only the CRD. In particular, plugin/kubernetes/sample.yaml is an example
            # Pipe, not a production route to apply. Flux generates a kustomization.yaml for
            # this plain-YAML path.
            ignore=textwrap.dedent(
                """\
                /*
                !/plugin
                /plugin/*
                !/plugin/kubernetes
                /plugin/kubernetes/*
                !/plugin/kubernetes/crd.yaml
                """
            ),
        )


def write_manifests(root: Path) -> Sources:
    app = App()
    sources = Sources(Chart(app, "git-repositories", disable_resource_name_hashes=True))
    write_app(root, OUTPUT_DIR, app)
    return sources


def crds(
    chart: Chart,
    name: str,
    source: GitRepository,
    *,
    path: str,
    interval: str,
    timeout: str,
    description: str | None = None,
) -> Kustomization:
    """Apply upstream CRDs without pruning. Deleting a CRD also deletes every instance."""
    return flux_kustomization(
        chart, name, source, path=path, interval=interval, timeout=timeout, prune=False, description=description
    )
