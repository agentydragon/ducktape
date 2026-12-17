"""The Receiver that takes pushes to haku-state's GitLab project and fetches both haku-state
sources, so the `haku-state-workloads` apply follows a push without waiting for the poll.
tf/gitops/gitlab owns the project hook and its token Secret; GitLab's token header verifies
each hit.

Operator-owned (NOT in Haku's haku-state): a Receiver lists resources to force-reconcile,
which the notification-controller patches cluster-wide, a cross-namespace primitive we
deliberately keep out of Haku's hands. The `haku-state-write` source it fetches is Haku's own
(haku-sandbox), referenced cross-namespace.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from flux_receiver_crds.io.fluxcd.toolkit.notification import (
    Receiver,
    ReceiverSpec,
    ReceiverSpecSecretRef,
    ReceiverSpecType,
)

from cluster.cdk8s.haku.namespace import NAMESPACE
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.providers.flux.notification import ReceiverResource

NAME = "haku-ui-image-webhook"
OUTPUT_DIR = f"{GENERATED_ROOT}/haku/ui-image-webhook"
_RECEIVER_NAMESPACE = "flux-system"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    Receiver(
        chart,
        "gitlab-receiver",
        metadata=ApiObjectMetadata(name="haku-state-gitlab", namespace=_RECEIVER_NAMESPACE),
        spec=ReceiverSpec(
            type=ReceiverSpecType.GITLAB,
            events=["Push Hook"],
            secret_ref=ReceiverSpecSecretRef(name="haku-state-gitlab-webhook"),
            resources=[
                ReceiverResource.git_repository("haku-state", namespace=_RECEIVER_NAMESPACE),
                ReceiverResource.git_repository("haku-state-write", namespace=NAMESPACE),
            ],
        ),
    )
    return chart
