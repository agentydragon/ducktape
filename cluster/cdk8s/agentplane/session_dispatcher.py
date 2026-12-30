"""Shared control plane address."""

from cluster.cdk8s.service_ref import ServiceRef

NAME = "controlplane"


def sessions_service(namespace: str) -> ServiceRef:
    return ServiceRef.grpc_service(namespace=namespace, name=NAME)
