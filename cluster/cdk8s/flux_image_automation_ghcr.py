"""Flux image automation for this repository: the `all-images` ImageUpdateAutomation, its trial
sibling for the rendered branch, and the authenticated GitRepositories they push through.
"""

from __future__ import annotations

from cdk8s import App, Chart

from cluster.cdk8s import ducktape_flux
from cluster.cdk8s.image_automation import ImageUpdatePush
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT

OUTPUT_DIR = f"{GENERATED_ROOT}/flux-image-automation-ghcr"
AUTOMATION_NAME = "all-images"


def automation_chart(app: App) -> Chart:
    chart = Chart(app, "image-update-automation", disable_resource_name_hashes=True)
    ImageUpdatePush(
        chart,
        "image-update-push",
        name=AUTOMATION_NAME,
        source_name="ducktape-write",
        source_description="Authenticated checkout of ducktape's rendered branch for image automation pushes. "
        "The root flux-system GitRepository stays anonymous so Terraform can cold-bootstrap Flux before this "
        "SOPS-managed GitHub App Secret exists.",
        url=ducktape_flux.REPOSITORY_URL,
        branch=ducktape_flux.RENDERED_BRANCH,
        path=f"./{HAND_WRITTEN_ROOT}",
        sparse_checkout=[f"{HAND_WRITTEN_ROOT}/"],
        # The automation reads only this source's URL, branch and credentials and clones on its own;
        # nothing reads the fetched artifact, so frequent polling just re-downloads the repo.
        source_interval="24h",
        # The rendered branch shares no history with BRANCH, but keep the other ducktape sources'
        # allowance (ducktape_flux.CLONE_TIMEOUT) until its clone has been timed.
        source_timeout=ducktape_flux.CLONE_TIMEOUT,
    )
    # Trial: writes the same pins to the rendered branch, which nothing deploys from yet
    # (cluster/rendered/README.md). Flux deploys the pins `all-images` writes to BRANCH.
    ImageUpdatePush(
        chart,
        "rendered-image-update-push",
        name=f"{AUTOMATION_NAME}-rendered",
        description="Trial sibling of `all-images` that writes image pins to the rendered branch.",
        source_name="ducktape-write-rendered",
        source_description="Authenticated checkout of ducktape's rendered branch for image automation pushes.",
        url=ducktape_flux.REPOSITORY_URL,
        branch=ducktape_flux.RENDERED_BRANCH,
        path=f"./{HAND_WRITTEN_ROOT}",
        sparse_checkout=[f"{HAND_WRITTEN_ROOT}/"],
        source_interval="24h",
        # The rendered branch shares no history with BRANCH, but keep the other ducktape sources'
        # allowance until its clone has been timed.
        source_timeout=ducktape_flux.CLONE_TIMEOUT,
    )
    return chart
