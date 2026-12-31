"""Upstream tofu-controller chart, its separately managed CRD, and runner image tracking.

The pinned CRD comes from the same chart release. Flux applies it separately because Helm
does not upgrade CRDs in a chart's crds directory. The runner image extends the matching
upstream release with the cluster's provider mirror; its tag is an image pin (`write_runner_tag`).

`values` is an untyped dict: Helm values carry no schema for `cdk8s_import` to ingest.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart, Include
from flux_helm.io.fluxcd.toolkit.helm import (
    HelmReleaseSpecInstall,
    HelmReleaseSpecInstallCrds,
    HelmReleaseSpecInstallRemediation,
    HelmReleaseSpecUpgrade,
    HelmReleaseSpecUpgradeCrds,
)
from flux_imagerepository_crds.io.fluxcd.toolkit.image import ImageRepository, ImageRepositorySpec
from python.runfiles import Runfiles

from cluster.cdk8s import flux, image_pins, terraform
from cluster.cdk8s.helm import ChartPin, helm_release, https_helm_repository
from cluster.cdk8s.image_automation import newest_ci_tag_policy
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.vpa.policy import requests_only_vpa

NAME = "tofu-controller"
NAMESPACE = "flux-system"
OUTPUT_DIR = f"{GENERATED_ROOT}/tofu-controller"
VPA_NAME = f"{NAME}-vpa"
VPA_OUTPUT_DIR = f"{GENERATED_ROOT}/{VPA_NAME}"
RUNNER_NAME = "tf-runner"
RUNNER_IMAGE = "ghcr.io/agentydragon/tf-runner"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/tofu-controller-runner-tag"
_INTERVAL = "15m"
_RUNNER_TAG_PATCH = "runner-tag.yaml"
_CRD = "tofu_controller_crd/file/crds.yaml"


_CHART = ChartPin(repository="https://flux-iac.github.io/tofu-controller", chart="tofu-controller", version="0.17.0")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    # Bazel runfiles expose data files through symlinks, while cdk8s's local-file loader checks
    # lstat() and therefore treats those paths as empty. Resolve the runfile to its real file first.
    crd = Include(chart, "terraform-crd", url=str((Runfiles.CreateOrRaise().root() / _CRD).resolve()))
    for obj in crd.api_objects:
        # Pruning the CRD would delete every Terraform with it.
        obj.metadata.add_annotation("kustomize.toolkit.fluxcd.io/prune", "disabled")
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=https_helm_repository(chart, NAME, NAMESPACE, url=_CHART.repository),
        chart=_CHART.chart,
        version=_CHART.version,
        interval=_INTERVAL,
        install=HelmReleaseSpecInstall(
            crds=HelmReleaseSpecInstallCrds.SKIP, remediation=HelmReleaseSpecInstallRemediation(retries=3)
        ),
        upgrade=HelmReleaseSpecUpgrade(crds=HelmReleaseSpecUpgradeCrds.SKIP),
        values={
            "featureGates": {"externalArtifact": True},
            # Gitops Terraform CRs read their module's `ExternalArtifact` in `flux.NAMESPACE`, not their own.
            "allowCrossNamespaceRefs": terraform.NAMESPACE != flux.NAMESPACE,
            "runner": {
                # Upgrade the runner and chart together (cluster/tf_runner/README.md).
                "image": {"repository": RUNNER_IMAGE, "tag": "unset"},
                "grpc": {"maxMessageSize": 50},  # MB, default 4 — defense against repo growth
                "serviceAccount": {"annotations": {"eks.amazonaws.com/role-arn": ""}},  # Not needed for on-prem
            },
            # Security context for Terraform runner pods
            "podSecurityContext": {"runAsNonRoot": True, "runAsUser": 65532, "fsGroup": 65532},
            # Resource limits for runner pods
            "resources": {"limits": {"cpu": "1000m", "memory": "1Gi"}, "requests": {"cpu": "100m", "memory": "128Mi"}},
            "logLevel": "info",
        },
    )
    newest_ci_tag_policy(
        chart,
        ImageRepository(
            chart,
            f"{RUNNER_NAME}-image-repository",
            metadata=ApiObjectMetadata(name=RUNNER_NAME, namespace=NAMESPACE),
            spec=ImageRepositorySpec(image=RUNNER_IMAGE, interval="5m"),
        ),
    )
    return chart


def write_runner_tag(root: Path) -> None:
    """Write the Component that sets the HelmRelease's runner tag to the newest CI build."""
    directory = root / PINS_DIR
    image_pins.write_yaml(
        directory / "kustomization.yaml",
        {
            "apiVersion": "kustomize.config.k8s.io/v1alpha1",
            "kind": "Component",
            "patches": [{"path": _RUNNER_TAG_PATCH}],
        },
    )
    # Image automation edits YAML values, so the pin cannot sit in an inline `patch` string. As a file the
    # patch is validated as a HelmRelease, which requires `interval`.
    image_pins.write_yaml(
        directory / _RUNNER_TAG_PATCH,
        {
            "apiVersion": "helm.toolkit.fluxcd.io/v2",
            "kind": "HelmRelease",
            "metadata": {"name": NAME, "namespace": NAMESPACE},
            "spec": {"interval": _INTERVAL, "values": {"runner": {"image": {"tag": image_pins.tag(RUNNER_NAME)}}}},
        },
    )


def vpa_chart(app: App) -> Chart:
    chart = Chart(app, VPA_NAME, disable_resource_name_hashes=True)
    requests_only_vpa(chart, NAME, namespace=NAMESPACE, container_name=NAME, update_mode="Initial")
    return chart
