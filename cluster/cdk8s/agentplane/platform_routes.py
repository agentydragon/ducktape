"""The Agentplane services runners call over the egress sidecar's shared platform listener
(`PlatformRoutes` in agentplane/egress/sidecar/config.proto): model configuration, telemetry, and the exposed services
whose `environment_reach` is a platform route. From this one list come:
- the sidecar's routes and the runner's endpoint flags in the runner templates;
- the network rules on both ends.

The sidecar presents its SVID to model configuration and the exposed services through the central proxy. Telemetry
remains a direct unauthenticated route.
"""

from __future__ import annotations

from dataclasses import dataclass

from cdk8s import ApiObjectMetadata
from constructs import Construct
from more_itertools import one

from agentplane.egress.platform_routes import PLATFORM_ROUTES_PORT
from agentplane.egress.sidecar.config_pb2 import PlatformRoute, PlatformRoutes, RouteTransport
from agentplane.net.peertls.config import LLM_INGRESS_URI
from cluster.cdk8s.agentplane import llm_ingress
from cluster.cdk8s.agentplane.environment import ExposedServiceKey
from cluster.cdk8s.agentplane.exposed_services import EnvironmentReach, ExposedService, exposed_services
from cluster.cdk8s.monitoring import alloy_endpoints
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.service_ref import Pods, ServiceRef


@dataclass(frozen=True)
class Route:
    name: str
    service: ServiceRef
    transport: RouteTransport
    service_prefixes: tuple[str, ...]


def _exposed(service: ExposedService) -> Route:
    return Route(
        service.key.replace("_", "-"),
        service.endpoint.service,
        RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=service.endpoint.server_uri)),
        (f"/{service.service}/",),
    )


def egress_rules(namespace: str) -> Route:
    """The one route a command sandbox's or public-coder's sidecar carries."""
    return _exposed(
        one(service for service in exposed_services(namespace) if service.key is ExposedServiceKey.EGRESS_RULES)
    )


def model_config(namespace: str) -> Route:
    return Route(
        "model-config",
        llm_ingress.service(namespace),
        RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=LLM_INGRESS_URI)),
        ("/agentplane.llm_ingress.v1.ModelConfigService/",),
    )


def telemetry_route() -> Route:
    """The runner's local, unauthenticated gRPC hop to Alloy."""
    return Route(
        "telemetry",
        alloy_endpoints.OTLP_GRPC,
        RouteTransport(plaintext=RouteTransport.Plaintext()),
        (
            "/opentelemetry.proto.collector.trace.v1.TraceService/",
            "/opentelemetry.proto.collector.metrics.v1.MetricsService/",
            "/opentelemetry.proto.collector.logs.v1.LogsService/",
        ),
    )


def runner_routes(namespace: str) -> tuple[Route, ...]:
    return (
        telemetry_route(),
        model_config(namespace),
        *(
            _exposed(service)
            for service in exposed_services(namespace)
            if service.environment_reach is EnvironmentReach.PLATFORM_ROUTE
        ),
    )


def listener(*routes: Route, listen_host: str = "127.0.0.1") -> PlatformRoutes:
    """The sidecar's shared `platform_routes` listener and its method-selected routes."""
    return PlatformRoutes(
        listen_address=f"{listen_host}:{PLATFORM_ROUTES_PORT}",
        routes={
            route.name: PlatformRoute(
                service_prefixes=route.service_prefixes, upstream=route.service.authority, transport=route.transport
            )
            for route in routes
        },
    )


def listener_url(*, host: str = "127.0.0.1") -> str:
    """The shared platform route listener, in the caller's network namespace."""
    return f"http://{host}:{PLATFORM_ROUTES_PORT}"


class PlatformRouteFences(Construct):
    """`clients` may reach each route's service directly: egress on them and ingress on the service.
    Cilium unions these with each side's own policy."""

    def __init__(self, scope: Construct, id: str, *, namespace: str, clients: Pods) -> None:
        super().__init__(scope, id)
        fenced_routes = runner_routes(namespace)
        NetworkPolicy(
            self,
            "clients",
            metadata=ApiObjectMetadata(name="platform-route-clients", namespace=namespace),
            endpoint_selector=clients.selector,
            egress=[route.service.egress() for route in fenced_routes],
        )
        for route in fenced_routes:
            service_namespace = route.service.pods.namespace
            policy_name = (
                f"platform-route-{route.name}"
                if service_namespace == namespace
                else f"platform-route-{namespace}-{route.name}"
            )
            NetworkPolicy(
                self,
                route.name,
                metadata=ApiObjectMetadata(name=policy_name, namespace=service_namespace),
                endpoint_selector=route.service.pods.selector,
                ingress=[clients.admit(route.service.pod_port)],
            )
