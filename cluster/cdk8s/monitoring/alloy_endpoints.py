"""Workload identities and OTLP Service ports for the Alloy collectors."""

from cluster.cdk8s.monitoring import alloy_node_collectors
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

CENTRAL_NAME = "alloy"
SYSLOG_NAME = "alloy-syslog"


def _pods(name: str) -> Pods:
    # The Helm chart sets this label from the release name or its nameOverride.
    return Pods.for_app(namespace=NAMESPACE, name=name)


CENTRAL = _pods(CENTRAL_NAME)
TALOS = _pods(alloy_node_collectors.TALOS_NAME)
# The only node-local collector on the pod network, so the only one a NetworkPolicy admits.
# The host-network Talos collector reaches pods on its own node as Cilium's local host.
NIXOS = _pods(alloy_node_collectors.NIXOS_NAME)
SYSLOG = _pods(SYSLOG_NAME)

OTLP_GRPC = ServiceRef(name=CENTRAL_NAME, port=Port(name="otlp-grpc", number=4317), pods=CENTRAL)
OTLP_HTTP = ServiceRef(name=CENTRAL_NAME, port=Port(name="otlp-http", number=4318), pods=CENTRAL)
OTLP_GRPC_ENDPOINT = f"http://{OTLP_GRPC.authority}"
OTLP_HTTP_ENDPOINT = f"http://{OTLP_HTTP.authority}"
