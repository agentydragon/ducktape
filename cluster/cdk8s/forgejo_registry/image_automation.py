"""Authenticated Flux scans for the ducktape-ci Forgejo registry.

This chart tracks Ducktape devel tags and Attendant main tags. Platform Sessions declares its provider images in its own
chart and tracks main tags. The tenant Receiver filters package pushes for both rosters.
The ImageUpdateAutomation in flux-image-automation-ghcr writes the selected tags to
each workload's image-pins/ Component.
"""

from __future__ import annotations

import json
from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart
from flux_imagerepository_crds.io.fluxcd.toolkit.image import (
    ImageRepository,
    ImageRepositorySpec,
    ImageRepositorySpecSecretRef,
)
from python.runfiles import Runfiles

from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.forgejo_registry import pull_credentials
from cluster.cdk8s.image_automation import newest_ci_tag_policy
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from devinfra.ci.image_registry import Registry

NAME = "flux-image-automation-forgejo"
# Flux's own namespace, where the image-reflector controller reads these.
NAMESPACE = "flux-system"
OUTPUT_DIR = f"{GENERATED_ROOT}/flux-image-automation-forgejo"
REGISTRY = "git.allegedly.works/ducktape-ci"

# Repository path for the entries whose image is not named after their policy.
_REPOSITORIES = {"grocy-mcp-oidc-server": "grocy-mcp", "tana-mcp": "tana-desktop"}

# Published to Forgejo outside `image_targets.json`: by the Nix image workflow, by a dedicated
# workflow (`tabbyapi-image.yml`), or by hand.
_UNLISTED_IMAGES = (
    # keep-sorted start
    "agentplane-environment-firecracker",
    "agentplane-environment-vm",
    "agentplane-sandbox",
    "agentplane-sandbox-build",
    "cpap-gateway",
    "environment-tools",
    "public-coder-agent",
    "rtl-tcp",
    "tabbyapi",
    "tana-mcp",
    "website",
    # keep-sorted end
)


def _roster_images() -> set[str]:
    """Policy names of the images the CI roster publishes to Forgejo."""
    policies = {package: policy for policy, package in _REPOSITORIES.items()}
    roster = json.loads(
        Path(str(Runfiles.CreateOrRaise().root() / "ducktape/devinfra/ci/image_targets.json")).read_text()
    )
    return {
        policies.get(name, name) for name, spec in roster["images"].items() if spec.get("registry") == Registry.FORGEJO
    }


# The ImagePolicy takes the entry's name, and that name is
# what an image-pins/ Component's marker references
# (`{"$imagepolicy": "flux-system:<name>:tag"}`), so renaming one is a coordinated change
# across every directory that pins the image -- not a rename here.
IMAGES = tuple(sorted(_roster_images() | set(_UNLISTED_IMAGES)))

MAIN_IMAGES = ("attendant",)


def package_name(image: str) -> str:
    """The Forgejo package name used by both the registry scan and the push webhook."""
    return _REPOSITORIES.get(image, image)


def track_ci_image(chart: Chart, name: str, *, prefix: str) -> None:
    """Scan the private package in flux-system and select its newest CI tag for the given branch."""
    repository = ImageRepository(
        chart,
        f"{name}-repository",
        metadata=ApiObjectMetadata(name=name, namespace=NAMESPACE),
        spec=ImageRepositorySpec(
            image=f"{REGISTRY}/{package_name(name)}",
            interval="5m",
            secret_ref=ImageRepositorySpecSecretRef(name=pull_credentials.SECRET_NAME),
        ),
    )
    newest_ci_tag_policy(chart, repository, prefix=prefix)


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    for name in IMAGES:
        track_ci_image(chart, name, prefix="devel")
    for name in MAIN_IMAGES:
        track_ci_image(chart, name, prefix="main")
    return chart


def flux_image_automation_forgejo(
    chart: Chart, directory: RenderedDirectory, flux_image_automation_ghcr: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        retry_interval=None,
        wait=None,
        depends_on=flux_kustomization_depends_on_many(flux_image_automation_ghcr),
        description=(
            "Image automation for images hosted in our Forgejo registry "
            "(authenticated scans via the reflected ducktape-ci credential)."
        ),
    )
