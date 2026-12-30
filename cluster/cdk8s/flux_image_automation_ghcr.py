"""Flux image automation for this repository: the `all-images` ImageUpdateAutomation, the
authenticated GitRepository it pushes through, and the GitHub dispatch that asks CI to
render each pushed pin commit.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from flux_alert_crds.io.fluxcd.toolkit.notification import (
    Alert,
    AlertSpec,
    AlertSpecEventSeverity,
    AlertSpecEventSources,
    AlertSpecEventSourcesKind,
    AlertSpecProviderRef,
)
from flux_provider_crds.io.fluxcd.toolkit.notification import (
    Provider,
    ProviderSpec,
    ProviderSpecSecretRef,
    ProviderSpecType,
)

from cluster.cdk8s import ducktape_flux
from cluster.cdk8s.image_automation import GITHUB_APP_NAMESPACE, GITHUB_APP_SECRET, ImageUpdatePush
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT

OUTPUT_DIR = f"{GENERATED_ROOT}/flux-image-automation-ghcr"
AUTOMATION_NAME = "all-images"


def automation_chart(app: App) -> Chart:
    chart = Chart(app, "image-update-automation", disable_resource_name_hashes=True)
    push = ImageUpdatePush(
        chart,
        "image-update-push",
        name=AUTOMATION_NAME,
        source_name="ducktape-write",
        source_description="Authenticated ducktape checkout for image automation pushes. The root flux-system "
        "GitRepository stays anonymous so Terraform can cold-bootstrap Flux before this SOPS-managed GitHub "
        "App Secret exists.",
        url=ducktape_flux.REPOSITORY_URL,
        branch=ducktape_flux.BRANCH,
        path=f"./{HAND_WRITTEN_ROOT}",
        sparse_checkout=[f"{HAND_WRITTEN_ROOT}/"],
        # The automation reads only this source's URL, branch and credentials and clones on its own;
        # nothing reads the fetched artifact, so frequent polling just re-downloads the repo.
        source_interval="24h",
        # Same ~519 MB clone as every other ducktape source, and `sparse_checkout` above does not
        # shrink it. See ducktape_flux.CLONE_TIMEOUT.
        source_timeout=ducktape_flux.CLONE_TIMEOUT,
    )
    # GitHub runs no workflow for the automation's `[skip ci]` pushes, so the rendered branch
    # (cluster/rendered/README.md) would miss them. The controller reports a push as an info
    # event and an unchanged reconciliation only as a trace event, so each push sends one
    # `repository_dispatch` of type `ImageUpdateAutomation/all-images.flux-system`, which
    # .github/workflows/rendered-manifests.yml names as its trigger. The App's `Contents`
    # write permission covers the dispatch.
    dispatch = Provider(
        chart,
        "render-dispatch-provider",
        metadata=ApiObjectMetadata(name="render-dispatch", namespace=GITHUB_APP_NAMESPACE),
        spec=ProviderSpec(
            type=ProviderSpecType.GITHUBDISPATCH,
            address=ducktape_flux.REPOSITORY_URL.removesuffix(".git"),
            secret_ref=ProviderSpecSecretRef(name=GITHUB_APP_SECRET),
        ),
    )
    Alert(
        chart,
        "render-dispatch-alert",
        metadata=ApiObjectMetadata(
            name="render-dispatch",
            namespace=GITHUB_APP_NAMESPACE,
            annotations={"description": "Asks GitHub to render the manifests after an image pin push."},
        ),
        spec=AlertSpec(
            provider_ref=AlertSpecProviderRef(name=dispatch.name),
            event_severity=AlertSpecEventSeverity.INFO,
            event_sources=[
                AlertSpecEventSources(
                    kind=AlertSpecEventSourcesKind.IMAGE_UPDATE_AUTOMATION,
                    name=push.automation.name,
                    namespace=GITHUB_APP_NAMESPACE,
                )
            ],
        ),
    )
    return chart
