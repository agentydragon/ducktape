"""Flux Kustomizations for the snapshot-controller component."""

from __future__ import annotations

from textwrap import dedent

from cdk8s import Chart
from flux_gitrepository_crds.io.fluxcd.toolkit.source import GitRepository
from flux_kustomize.io.fluxcd.toolkit.kustomize import (
    KustomizationSpecImages,
    KustomizationSpecPatches,
    KustomizationSpecPatchesTarget,
)

from cluster.cdk8s import node_scheduling
from cluster.cdk8s.flux import Kustomization, flux_kustomization
from cluster.cdk8s.namespaces import VPA_UPDATE_MODE_LABEL, Vpa


def snapshot_controller(chart: Chart, source: GitRepository, *, version: str) -> Kustomization:
    name = "snapshot-controller"
    return flux_kustomization(
        chart,
        name,
        source,
        path="./deploy/kubernetes/snapshot-controller",
        timeout="5m",
        images=[KustomizationSpecImages(name="registry.k8s.io/sig-storage/snapshot-controller", new_tag=version)],
        patches=[
            KustomizationSpecPatches(
                target=KustomizationSpecPatchesTarget(
                    kind="Deployment", name="snapshot-controller", namespace="kube-system"
                ),
                patch=dedent(f"""\
                    apiVersion: apps/v1
                    kind: Deployment
                    metadata:
                      name: {name}
                      namespace: kube-system
                      annotations:
                        {VPA_UPDATE_MODE_LABEL}: {Vpa.AUTO}
                    spec:
                      strategy:
                        rollingUpdate:
                          maxSurge: 1
                          maxUnavailable: 0
                      template:
                        spec:
                          containers:
                            - name: snapshot-controller
                              args:
                                - --v=2
                                - --leader-election=true
                                - --feature-gates=CSIVolumeGroupSnapshot=false
                          nodeSelector:
                            {node_scheduling.ZONE_LABEL}: {node_scheduling.HIL_OVH_ZONE}
                          affinity:
                            podAntiAffinity:
                              requiredDuringSchedulingIgnoredDuringExecution:
                                - topologyKey: kubernetes.io/hostname
                                  labelSelector:
                                    matchLabels:
                                      app.kubernetes.io/name: {name}
                    """),
            )
        ],
    )
