"""Resource names and the internal Services of the Seaweed cluster."""

from cluster.cdk8s.seaweedfs import namespace
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

CLUSTER_NAME = "seaweedfs"
FILER_LOG_PURGE = "filer-log-purge"
MASTER_PODS = Pods(
    namespace=namespace.NAME,
    labels=(("app.kubernetes.io/component", "master"), ("app.kubernetes.io/name", CLUSTER_NAME)),
)
MASTER = ServiceRef(name=f"{CLUSTER_NAME}-master", port=Port(name="master-http", number=9333), pods=MASTER_PODS)
MASTER_METRICS_PORT = 9321
VOLUME_PODS = Pods(
    namespace=namespace.NAME,
    labels=(("app.kubernetes.io/component", "volume"), ("app.kubernetes.io/name", CLUSTER_NAME)),
)
VOLUME_HTTP_PORT = 8444  # The operator's default; cluster.py does not set it.
VOLUME_METRICS_PORT = 9325


def _volume_statefulset_name(group: str) -> str:
    return f"{CLUSTER_NAME}-volume-{group}"


def volume_service_fqdn(group: str) -> str:
    """The operator's Service in front of the single volume server of `volume_topology` group `group`."""
    return f"{_volume_statefulset_name(group)}-0.{namespace.NAME}.svc.cluster.local"


def volume_peer_fqdn(group: str) -> str:
    """The group's single Pod through the operator's headless peer Service."""
    sts = _volume_statefulset_name(group)
    return f"{sts}-0.{sts}-peer.{namespace.NAME}.svc.cluster.local"


S3 = ServiceRef(
    name=f"{CLUSTER_NAME}-s3",
    port=Port(name="s3-http", number=8333),
    pods=Pods(
        namespace=namespace.NAME,
        labels=(("app.kubernetes.io/component", "s3"), ("app.kubernetes.io/name", CLUSTER_NAME)),
    ),
)
# Clients take either an HTTP URL or a bare authority with a separate TLS setting.
S3_AUTHORITY = f"{S3.host}:{S3.port.number}"
S3_HTTP_URL = f"http://{S3_AUTHORITY}"
