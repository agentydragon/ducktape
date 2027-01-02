"""The gRPC services agents can discover. Only annotated unary methods become tools and Actions.

From this one list come the Action Service's grpc groups and endpoints, the MCP Edge and Central Sampler tool peers
and their network rules, the Environment sidecar's platform routes, the central proxy's passthrough targets and the
`agentplane` CLI's `AGENTPLANE_RPC_SERVICES`. An environment offers a subset as tools and Actions
(`ActionsProps.exposed_services`). Direct peers use that set; separately configured profiles offer Actions.
"""

from __future__ import annotations

from collections.abc import Iterable
from dataclasses import dataclass
from enum import Enum, auto

from cdk8s import ApiObjectMetadata
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from more_itertools import one

from agentplane.action_service import config_pb2
from agentplane.action_service.api import action_service_pb2, executor_kind_pb2
from agentplane.cli import config_pb2 as cli_config_pb2  # collides with the Action Service's config_pb2
from agentplane.controlplane.environments.api import environment_service_pb2, process_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.docs.api import docs_pb2
from agentplane.egress.api import egress_admin_pb2, egress_rules_pb2
from agentplane.env.api import executor_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with the Action Service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    EGRESS_PROXY_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    THREADS_URI,
)
from agentplane.policy.api import policy_service_pb2
from agentplane.thread_service.api import threads_pb2
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    docs,
    egress,
    history_service,
    policy_controller,
    session_dispatcher,
    threads,
)
from cluster.cdk8s.agentplane.environment import Environment, ExposedServiceKey
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.service_ref import Pods, ServiceRef

# Bounds each call as the caller or as the Action Service, including a 30-second History wait.
_ENDPOINT_TIMEOUT_SECONDS = 40
# The `agentplane` CLI's service list, ProtoJSON of `rpc_services`. The CLI reads it as `invocation.RPCServicesVariable`.
RPC_SERVICES_ENV = "AGENTPLANE_RPC_SERVICES"


class EnvironmentReach(Enum):
    # The sidecar's platform listener routes it by service name and opens TLS to it through the central proxy.
    PLATFORM_ROUTE = auto()
    # Environments call its own address through the sidecar's HTTPS proxy, which the central proxy passes through.
    PROXY_CONNECT = auto()


@dataclass(frozen=True)
class Endpoint:
    """A serving gRPC listener. Its key names it in the Action Service's `grpc_endpoints`."""

    key: str
    service: ServiceRef
    server_uri: str


@dataclass(frozen=True)
class ExposedService:
    key: ExposedServiceKey
    title: str
    description: str
    # The full proto service name.
    service: str
    endpoint: Endpoint
    # None: Environments cannot reach it.
    environment_reach: EnvironmentReach | None
    direct_only: bool = False


def _sessions(namespace: str) -> Endpoint:
    """The control plane listener, which serves the Session Dispatcher and EnvironmentService."""
    return Endpoint("sessions", session_dispatcher.sessions_service(namespace), SESSION_DISPATCHER_URI)


def _history(namespace: str) -> Endpoint:
    return Endpoint("history", history_service.service(namespace), HISTORY_SERVICE_URI)


def exposed_services(namespace: str) -> tuple[ExposedService, ...]:
    """Every exposed service, in the order tool peers list them."""
    sessions = _sessions(namespace)
    egress_admin = Endpoint("egress", egress.admin(namespace), EGRESS_PROXY_URI)
    return (
        ExposedService(
            ExposedServiceKey.ENVIRONMENTS,
            "Environments",
            "Find, create, configure, suspend, resume and delete Environments, and manage Volumes and storage pools.",
            environment_service_pb2.DESCRIPTOR.services_by_name["EnvironmentService"].full_name,
            sessions,
            EnvironmentReach.PLATFORM_ROUTE,
        ),
        ExposedService(
            ExposedServiceKey.EXECUTOR,
            "Executor",
            "Use native gRPC to run processes in an Environment bound to your Identity. No Executor Actions.",
            executor_pb2.DESCRIPTOR.services_by_name["Executor"].full_name,
            sessions,
            EnvironmentReach.PLATFORM_ROUTE,
        ),
        ExposedService(
            ExposedServiceKey.PROCESSES,
            "Processes",
            "Start and interact with processes in an Environment bound to your Identity.",
            process_service_pb2.DESCRIPTOR.services_by_name["ProcessService"].full_name,
            sessions,
            EnvironmentReach.PLATFORM_ROUTE,
            # A named Action's login Identity cannot be bound to an Environment.
            direct_only=True,
        ),
        ExposedService(
            ExposedServiceKey.SESSIONS,
            "Sessions",
            "Create and control Sessions, their mailboxes and inbox subscriptions. Submit input after creation.",
            session_dispatcher_pb2.DESCRIPTOR.services_by_name["SessionDispatcherService"].full_name,
            sessions,
            EnvironmentReach.PROXY_CONNECT,
        ),
        ExposedService(
            ExposedServiceKey.HISTORY,
            "History",
            "Read retained Session turns, summaries, and event pages.",
            history_service_pb2.DESCRIPTOR.services_by_name["HistoryService"].full_name,
            _history(namespace),
            EnvironmentReach.PLATFORM_ROUTE,
        ),
        ExposedService(
            ExposedServiceKey.DOCS,
            "Guides",
            "Read published Agentplane workflow guides.",
            docs_pb2.DESCRIPTOR.services_by_name["DocsService"].full_name,
            Endpoint("docs", docs.grpc_service(namespace), docs.URI),
            EnvironmentReach.PROXY_CONNECT,
        ),
        ExposedService(
            ExposedServiceKey.THREADS,
            "Threads",
            "Read, post and edit authored Thread messages. Approved Actions can act as a named Threads admin.",
            threads_pb2.DESCRIPTOR.services_by_name["ThreadService"].full_name,
            Endpoint("threads", threads.service(namespace), THREADS_URI),
            None,
        ),
        ExposedService(
            ExposedServiceKey.ACTIONS,
            "Actions",
            "Find past Action requests, with their arguments and results.",
            action_service_pb2.DESCRIPTOR.services_by_name["ActionService"].full_name,
            Endpoint("actions", actions.service(namespace), ACTIONS_URI),
            EnvironmentReach.PROXY_CONNECT,
        ),
        ExposedService(
            ExposedServiceKey.POLICY,
            "Policy",
            "Read Identities and policy records. Policy writes require an approved Action with PolicyService authority.",
            policy_service_pb2.DESCRIPTOR.services_by_name["PolicyService"].full_name,
            Endpoint("policy", policy_controller.tls_service(namespace), POLICY_CONTROLLER_URI),
            EnvironmentReach.PLATFORM_ROUTE,
        ),
        ExposedService(
            ExposedServiceKey.EGRESS_RULES,
            "Egress rules",
            "Read the hosts, methods and paths your egress policies let you reach, and your credential placeholders. "
            "The Action Service has no egress rules: call this RPC as yourself.",
            egress_rules_pb2.DESCRIPTOR.services_by_name["EgressRulesService"].full_name,
            egress_admin,
            EnvironmentReach.PLATFORM_ROUTE,
        ),
        ExposedService(
            ExposedServiceKey.EGRESS_ADMIN,
            "Egress decisions and health",
            "Read the egress proxy's health and the requests it allowed or refused. "
            "The receiver limits results to the selected caller's authority.",
            egress_admin_pb2.DESCRIPTOR.services_by_name["EgressAdminService"].full_name,
            egress_admin,
            EnvironmentReach.PLATFORM_ROUTE,
        ),
    )


def exposed_service(namespace: str, key: ExposedServiceKey) -> ExposedService:
    return one(service for service in exposed_services(namespace) if service.key is key)


def rpc_services(services: Iterable[ExposedService], *, platform_listener: str) -> cli_config_pb2.RpcServices:
    """The `agentplane` CLI's list of `services` it can reach from an Environment, under their keys.

    `platform_listener` is the sidecar platform listener's URL as the CLI reaches it."""
    return cli_config_pb2.RpcServices(
        services=[
            cli_config_pb2.RpcService(
                name=service.key,
                service=service.service,
                url=(
                    platform_listener
                    if service.environment_reach is EnvironmentReach.PLATFORM_ROUTE
                    else f"http://{service.endpoint.service.authority}"
                ),
            )
            for service in services
            if service.environment_reach is not None
        ]
    )


def egress_rules_rpc_services(namespace: str, *, platform_listener: str) -> cli_config_pb2.RpcServices:
    """The CLI's list beside a sidecar that carries only `platform_routes.egress_rules`."""
    return rpc_services(
        (exposed_service(namespace, ExposedServiceKey.EGRESS_RULES),), platform_listener=platform_listener
    )


def offered(env: Environment) -> tuple[ExposedService, ...]:
    """The exposed services this environment offers its agents."""
    return tuple(service for service in exposed_services(env.namespace) if service.key in env.actions.exposed_services)


def proxy_passthrough_services(namespace: str) -> tuple[ServiceRef, ...]:
    """What Environments reach through the central proxy, besides its own admin API, which it always passes through."""
    admin = egress.admin(namespace)
    return tuple(
        dict.fromkeys(
            service.endpoint.service
            for service in exposed_services(namespace)
            if service.environment_reach is not None and service.endpoint.service != admin
        )
    )


def _reflected_services(env: Environment) -> tuple[ExposedService, ...]:
    if env.actions.exposed_caller_profile_id is None:
        return ()
    return tuple(service for service in offered(env) if not service.direct_only)


def service_action_groups(env: Environment) -> dict[str, config_pb2.ActionGroup]:
    """Attach the caller profiles for reflected RPCs and hand-written waits."""
    groups: dict[str, config_pb2.ActionGroup] = {}
    for service in _reflected_services(env):
        groups[service.key] = config_pb2.ActionGroup(
            title=service.title,
            description=service.description,
            executor=config_pb2.Executor(
                executor_kind=executor_kind_pb2.EXECUTOR_KIND_GRPC,
                description=(
                    "Call the service with the authority selected by the Action's execution profile. "
                    "To act as yourself, call the RPC directly."
                ),
                endpoint=service.endpoint.key,
                service=service.service,
            ),
            available=True,
            caller_profile_id=env.actions.exposed_caller_profile_id,
        )
    history_wait = env.actions.history_wait
    if history_wait is not None:
        groups[actions.HISTORY_WAIT_GROUP] = config_pb2.ActionGroup(
            title="History waits",
            description=(
                "Wait for a turn to complete in a Session's retained History using each Action's selected authority."
            ),
            executor=config_pb2.Executor(
                executor_kind=executor_kind_pb2.EXECUTOR_KIND_HISTORY_WAIT,
                description="Waits under the authority selected for the Action. See its allowed execution profiles.",
                endpoint=_history(env.namespace).key,
            ),
            available=True,
            caller_profile_id=history_wait.caller_profile_id,
        )
    environment_wait = env.actions.environment_wait
    if environment_wait is not None:
        groups[actions.ENVIRONMENT_WAIT_GROUP] = config_pb2.ActionGroup(
            title="Environment readiness waits",
            description="Wait for observed readiness on one exact Environment UID.",
            executor=config_pb2.Executor(
                executor_kind=executor_kind_pb2.EXECUTOR_KIND_ENVIRONMENT_WAIT,
                description="Watch Environment readiness as the calling Identity.",
                endpoint=_sessions(env.namespace).key,
            ),
            available=True,
            caller_profile_id=environment_wait.caller_profile_id,
        )
    return groups


def grpc_endpoints(env: Environment) -> dict[str, config_pb2.ServicePeer]:
    """The Action Service's peers for the endpoints its service groups name."""
    endpoints = {service.endpoint.key: service.endpoint for service in _reflected_services(env)}
    if env.actions.history_wait is not None:
        history = _history(env.namespace)
        endpoints[history.key] = history
    if env.actions.environment_wait is not None:
        sessions = _sessions(env.namespace)
        endpoints[sessions.key] = sessions
    return {
        key: actions.service_peer(endpoint.service, endpoint.server_uri, _ENDPOINT_TIMEOUT_SECONDS)
        for key, endpoint in sorted(endpoints.items())
    }


def configure_tools(scope: Construct, env: Environment) -> tuple[peertls_config_pb2.ToolPeer, ...]:
    """MCP Edge's and the Central Sampler's peers for the offered services, which they call as the agent, and the
    network rules between them."""
    services = offered(env)
    peers = tuple(
        peertls_config_pb2.ToolPeer(
            group=service.key,
            title=service.title,
            service=service.service,
            target=service.endpoint.service.authority,
            server_uri=service.endpoint.server_uri,
            refresh_interval=Duration(seconds=30),
            refresh_timeout=Duration(seconds=5),
            request_timeout=Duration(seconds=30),
        )
        for service in services
    )
    # The Action Service's own policy already admits both clients.
    used = {
        service.endpoint.key: service.endpoint.service
        for service in services
        if service.key is not ExposedServiceKey.ACTIONS
    }
    clients = {"mcp-edge": Pods.for_app(namespace=env.namespace, name="mcp-edge")}
    if env.central_sampler is not None and env.central_sampler.actions is not None:
        clients[central_sampler.NAME] = central_sampler.pods(env.namespace)
    for key, target in sorted(used.items()):
        name = f"rpc-tool-{key}"
        NetworkPolicy(
            scope,
            name,
            metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
            endpoint_selector=target.pods.selector,
            ingress=[pods.admit(target.pod_port) for pods in clients.values()],
        )
    if used:
        for client, pods in clients.items():
            name = f"rpc-tool-client-{client}"
            NetworkPolicy(
                scope,
                name,
                metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
                endpoint_selector=pods.selector,
                egress=[target.egress() for _, target in sorted(used.items())],
            )
    return peers
