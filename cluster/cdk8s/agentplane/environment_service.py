"""EnvironmentService uses the control plane listener and server identity."""

from agentplane.net.peertls.config import SESSION_DISPATCHER_URI
from cluster.cdk8s.agentplane import session_dispatcher
from cluster.cdk8s.service_ref import Port, ServiceRef

NAME = "environments"


def environments_service(namespace: str) -> ServiceRef:
    """Legacy selector for metrics and checks that the old RPC route is absent."""
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8082))


def peer(namespace: str) -> ServiceRef:
    return session_dispatcher.sessions_service(namespace)


def server_uri() -> str:
    return SESSION_DISPATCHER_URI
