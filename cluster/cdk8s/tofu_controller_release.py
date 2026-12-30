"""Upstream tofu-controller chart, its separately managed CRD, and runner image tracking.

The pinned CRD comes from the same chart release. Flux applies it separately because Helm
does not upgrade CRDs in a chart's crds directory. The runner image extends the matching
upstream release with the cluster's provider mirror. Pin it alongside the chart for coordinated rollout.

`values` is an untyped dict: Helm values carry no schema for `cdk8s_import` to ingest.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart, Include, Yaml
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
from cluster.cdk8s.helm import helm_release, https_helm_repository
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
# Component (`write_runner_tag`) patching the generated HelmRelease's runner tag with
# an $imagepolicy marker, so the all-images ImageUpdateAutomation re-pins it
# to the newest CI build. The literal below is only the initial value; the
# Component patch in PINS_DIR wins at kustomize build time.
PINS_DIR = f"{HAND_WRITTEN_ROOT}/tofu-controller-runner-tag"
_CRD = "tofu_controller_crd/file/crds.yaml"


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
        repository=https_helm_repository(chart, NAME, NAMESPACE, url="https://flux-iac.github.io/tofu-controller"),
        chart="tofu-controller",
        version="0.17.0",
        interval="15m",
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
                "image": {"repository": RUNNER_IMAGE, "tag": "devel-20261217181558-76e47e1"},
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
    image_pins.write_yaml(
        root / PINS_DIR / "kustomization.yaml",
        {
            "apiVersion": "kustomize.config.k8s.io/v1alpha1",
            "kind": "Component",
            "patches": [
                {
                    "target": {
                        "group": "helm.toolkit.fluxcd.io",
                        "version": "v2",
                        "kind": "HelmRelease",
                        "name": NAME,
                        "namespace": NAMESPACE,
                    },
                    "patch": Yaml.format_objects(
                        [
                            {
                                "apiVersion": "helm.toolkit.fluxcd.io/v2",
                                "kind": "HelmRelease",
                                "metadata": {"name": NAME, "namespace": NAMESPACE},
                                "spec": {"values": {"runner": {"image": {"tag": image_pins.tag(RUNNER_NAME)}}}},
                            }
                        ]
                    ),
                }
            ],
        },
    )


def vpa_chart(app: App) -> Chart:
    chart = Chart(app, VPA_NAME, disable_resource_name_hashes=True)
    requests_only_vpa(chart, NAME, namespace=NAMESPACE, container_name=NAME, update_mode="Initial")
    return chart
