"""The every-replica EnvironmentService endpoint on the Sandbox Controller."""

from agentplane.net.peertls.config import SANDBOX_CONTROLLER_URI, SESSION_DISPATCHER_URI
from cluster.cdk8s.agentplane import runner_gateway
from cluster.cdk8s.service_ref import Port, ServiceRef

NAME = "environments"


def environments_service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8082))


def peer(namespace: str, *, embedded: bool) -> ServiceRef:
    return runner_gateway.sessions_service(namespace) if embedded else environments_service(namespace)


def server_uri(*, embedded: bool) -> str:
    return SESSION_DISPATCHER_URI if embedded else SANDBOX_CONTROLLER_URI
