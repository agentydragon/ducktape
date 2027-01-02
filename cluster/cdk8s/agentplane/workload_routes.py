"""HTTP origins whose Environment sidecar presents its SVID to the service itself."""

from agentplane.egress.sidecar.config_pb2 import WorkloadRoute
from agentplane.net.peertls.config import ACTIONS_URI, LLM_INGRESS_URI, SESSION_DISPATCHER_URI
from cluster.cdk8s.agentplane import actions, docs, llm_ingress, session_dispatcher


def sidecar_routes(namespace: str) -> dict[str, WorkloadRoute]:
    routes: dict[str, WorkloadRoute] = {}
    for service, server_uri in (
        (actions.service(namespace), ACTIONS_URI),
        (docs.grpc_service(namespace), docs.URI),
        (llm_ingress.service(namespace), LLM_INGRESS_URI),
        (session_dispatcher.sessions_service(namespace), SESSION_DISPATCHER_URI),
    ):
        authority = service.authority
        routes[authority] = WorkloadRoute(upstream=authority, server_uri=server_uri)
    docs_service = docs.tls_service(namespace)
    routes[docs_service.authority] = WorkloadRoute(
        upstream=docs_service.authority, server_uri=docs.URI, server_only=True
    )
    return routes
