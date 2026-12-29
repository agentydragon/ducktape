"""Shared control plane address."""

from cluster.cdk8s.service_ref import Port, ServiceRef

NAME = "controlplane"


def sessions_service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8080))
