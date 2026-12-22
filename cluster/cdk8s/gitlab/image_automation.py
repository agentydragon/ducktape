"""Authenticated Flux scans for the images CI publishes to the GitLab registry.

This chart tracks Ducktape devel tags and Attendant main tags. Platform Sessions declares its provider images in its own
chart and tracks main tags. The ImageUpdateAutomation in flux-image-automation-ghcr writes the selected tags to
each workload's image-pins/ Component.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from flux_imagerepository_crds.io.fluxcd.toolkit.image import (
    ImageRepository,
    ImageRepositorySpec,
    ImageRepositorySpecSecretRef,
)

from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.image_automation import newest_ci_tag_policy
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

# A Forgejo-era name, kept: renaming the Flux Kustomization would hand its objects to a new owner.
NAME = "flux-image-automation-forgejo"
# Flux's own namespace, where the image-reflector controller reads these.
NAMESPACE = "flux-system"
OUTPUT_DIR = f"{GENERATED_ROOT}/flux-image-automation-forgejo"

# Images CI publishes to GitLab (`devinfra/ci/image_targets.json`). They kept their Forgejo-era
# ImageRepository and ImagePolicy names and Flux owner through the move. The ImagePolicy takes the
# entry's name, and that name is what an image-pins/ Component's marker references
# (`{"$imagepolicy": "flux-system:<name>:tag"}`), so renaming one is a coordinated change
# across every directory that pins the image -- not a rename here.
GITLAB_REGISTRY = "registry-gitlab.allegedly.works/agentydragon/ducktape"
# Written by `tf/gitops/gitlab` and reflected into flux-system and each consumer namespace.
GITLAB_PULL_SECRET = "ducktape-images-gitlab"
GITLAB_IMAGES = (
    # keep-sorted start
    "agentplane-action-service",
    "agentplane-app",
    "agentplane-central-sampler",
    "agentplane-control-plane",
    "agentplane-egress-proxy",
    "agentplane-egress-sidecar",
    "agentplane-environment-firecracker",
    "agentplane-environment-vm",
    "agentplane-firecracker-launcher",
    "agentplane-frontend",
    "agentplane-github-observer",
    "agentplane-history-service",
    "agentplane-llm-ingress",
    "agentplane-mcp-edge",
    "agentplane-policy-controller",
    "agentplane-runner-disk",
    "agentplane-runtime-gateway",
    "agentplane-sandbox",
    "agentplane-sandbox-build",
    # CLEANUP(added 2026-12-22): remove once agentplane-staging pins agentplane-control-plane,
    #   together with its devinfra/ci/image_targets.json entry.
    "agentplane-sessions",
    "agentplane-thread-service",
    "ai-session-archive-importer",
    "ai-session-archive-web",
    "aiquota-api",
    "airlock",
    "att-gateway-exporter",
    "attic-jwt-rotation",
    "authentik-jwt-rotation",
    "aw-server",
    "basalt",
    "claude-session-sync",
    "cli-proxy-api",
    "cpap-gateway",
    "cpap-sync",
    "crossplane-provider-agentplane",
    "crossplane-provider-attic",
    "crossplane-provider-buildbuddy",
    "environment-tools",
    "github-graphql-rate-exporter",
    "google-mcp",
    "grocy-mcp-oidc-server",
    "grocy-user-perms-provisioner",
    "haku-console",
    "haku-console-static",
    "homeassistant-component-installer",
    "homeassistant-onboarding",
    "homeassistant-token-provisioner",
    "llm-archive",
    "loki-read-proxy",
    "matrix-user-provisioner",
    "mcp-oauth-facade",
    "plaid-mcp-server",
    "plaid-mcp-sync",
    "plaid-spend",
    "platform-sessions-gateway",
    "props-backend",
    "props-llm-proxy",
    "props-registry-proxy",
    "roaming-node-controller",
    "rtl-tcp",
    "ssh-mcp",
    "stalwart",
    "study-casino",
    "tabbyapi",
    "tana-firebase-resigner",
    "tana-litellm-proxy",
    "tana-mcp",
    "vm-image-restart",
    "website",
    # keep-sorted end
)
# Like GITLAB_IMAGES, but tracking `main` tags (gaffer-private publishes from its main branch).
GITLAB_MAIN_IMAGES = ("attendant",)

# Repository path for the entries whose image is not named after their policy.
_REPOSITORIES = {"grocy-mcp-oidc-server": "grocy-mcp", "tana-mcp": "tana-desktop"}


def package_name(image: str) -> str:
    """The registry repository name, used by the registry scans."""
    return _REPOSITORIES.get(image, image)


def track_gitlab_image(chart: Chart, name: str, *, prefix: str) -> None:
    """Scan the GitLab repository and select its newest CI tag for the given branch."""
    repository = ImageRepository(
        chart,
        f"{name}-repository",
        metadata=ApiObjectMetadata(name=name, namespace=NAMESPACE),
        spec=ImageRepositorySpec(
            image=f"{GITLAB_REGISTRY}/{package_name(name)}",
            interval="5m",
            secret_ref=ImageRepositorySpecSecretRef(name=GITLAB_PULL_SECRET),
        ),
    )
    newest_ci_tag_policy(chart, repository, prefix=prefix)


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    for name in GITLAB_IMAGES:
        track_gitlab_image(chart, name, prefix="devel")
    for name in GITLAB_MAIN_IMAGES:
        track_gitlab_image(chart, name, prefix="main")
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
            "Image automation for images CI publishes to the GitLab registry "
            "(authenticated scans via the reflected ducktape-images-gitlab pull secret)."
        ),
    )
