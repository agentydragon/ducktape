"""Mirrors the rotator-published alloy-otlp bearer into every agent sandbox namespace,
where the session OTLP forwarder
(devinfra/claude/ensure_otel_forwarder.sh) reads it to authenticate Claude Code telemetry
relayed to alloy-otlp.allegedly.works. Same pattern as haku-mail-token (haku/mailbox/app.py): the
source is the flux-system Secret the authentik-jwt-rotation CronJob writes via its k8s_secret
output. The CronJob commits the SOPS-encrypted Secret beside this module.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart

from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.external_secrets.external_secret import (
    ClusterExternalSecret,
    ClusterSecretStoreRef,
    cluster_remote_data,
)

NAME = "alloy-otlp-bearer"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/agents/alloy-otlp-bearer"
# The rotator writes this path (authentik/jwt_roster.py).
SECRET_FILE = "cluster/cdk8s/alloy-otlp-bearer.sops.yaml"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    ClusterExternalSecret(
        chart,
        NAME,
        metadata=ApiObjectMetadata(name=NAME),
        # Least privilege: only namespaces whose sessions run the OTLP forwarder.
        namespaces=["claude-sandbox", "haku-sandbox"],
        secret_store_ref=ClusterSecretStoreRef.cluster("kubernetes-flux-system-secret-store"),
        refresh_interval="1m",
        data=[cluster_remote_data(NAME, "token")],
    )
    return chart
