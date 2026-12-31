"""The Policy Controller workload and its PolicyService endpoint."""

from __future__ import annotations

from collections.abc import Mapping, Set

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ContainerResources, Cpu, CpuResources, EnvValue, MemoryResources
from constructs import Construct
from google.protobuf import duration_pb2
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec

from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    MCP_EDGE_URI,
    POLICY_CONTROLLER_URI,
    SESSIONS_URI,
    THREADS_URI,
)
from agentplane.policy import config_pb2
from agentplane.policy.settings import CONFIG_FILE_ENV, DATABASE_URL_ENV
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import database, environment_service, workload_tls
from cluster.cdk8s.agentplane.environment import Environment, ExposedServiceKey
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.cert_manager.cluster_ca import WORKLOAD_ISSUER
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "policy-controller"
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-policy-controller"
_HEALTH_PORT = 8081
_TLS_PORT = 8083
# Per replica, and the service holds no other database connections.
_DATABASE_CONNECTIONS = 8
_BINDING_SWEEP_INTERVAL = duration_pb2.Duration(seconds=60)
# Bounds each Environment check, which answers a grant, revocation or registration request.
_ENVIRONMENT_SERVICE_TIMEOUT = duration_pb2.Duration(seconds=15)
_BINDING_EXPIRY_METRIC = "agentplane_policy_binding_expiry_overdue_seconds"
_OVERDUE_SECONDS = 300
_STARTUP_PERIOD_SECONDS = 5
# migrate.Run allows two minutes to connect and two to migrate; /healthz answers only after both.
_STARTUP_FAILURE_THRESHOLD = 60


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(64)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(256)


def metrics(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="metrics", number=8080))


def tls_service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc-tls", number=_TLS_PORT))


class PolicyController(Construct):
    """The controller's workload and service; fleet policy and monitoring are added separately."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        workload_namespaces: Set[str],
        database_url: EnvValue,
        policy_manager_services: Set[str],
        crossplane_provider_agentplane: Pods | None,
        workload_reader_namespaces: Mapping[str, Set[str]],
        workload_writer_namespaces: config_pb2.WorkloadWriterNamespaces | None = None,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        namespace = env.namespace
        endpoint = metrics(namespace)
        grpc_tls_service = tls_service(namespace)
        provider = () if crossplane_provider_agentplane is None else (CROSSPLANE_PROVIDER_AGENTPLANE_URI,)
        # The policy Action group's Action Service profile writes; PolicyService refuses its delegated callers' writes.
        offered = ExposedServiceKey.POLICY in env.actions.exposed_services
        action_writer = (ACTIONS_URI,) if offered else ()
        settings = config_pb2.Settings(
            policy_namespace=namespace,
            kubernetes=config_pb2.Kubernetes(
                environment_service=config_pb2.EnvironmentServicePeer(
                    target=environment_service.peer(namespace).authority,
                    request_timeout=_ENVIRONMENT_SERVICE_TIMEOUT,
                    tls=workload_tls.service_client_tls(
                        environment_service.server_uri(), client_uri=POLICY_CONTROLLER_URI
                    ),
                ),
                workload_issuance=config_pb2.WorkloadIssuance(
                    issuer=WORKLOAD_ISSUER.name,
                    # policy_controller_rbac.py grants the issuer the same namespaces.
                    namespaces=sorted(workload_namespaces),
                ),
            ),
            metrics_bind_address=f":{endpoint.port.number}",
            health_probe_bind_address=f":{_HEALTH_PORT}",
            rpc=workload_tls.service_listener(grpc_tls_service.pod_port),
            workload_reader_scopes={
                caller: config_pb2.Namespaces(namespaces=sorted(workload_reader_namespaces[caller]))
                for caller in sorted(workload_reader_namespaces)
            },
            workload_writer_namespaces=workload_writer_namespaces,
            # The Session Dispatcher reads as the gateway Sessions SVID, its only client certificate.
            reader_services=sorted(
                {
                    *provider,
                    *policy_manager_services,
                    ACTIONS_URI,
                    APP_URI,
                    EGRESS_PROXY_URI,
                    SESSIONS_URI,
                    HISTORY_SERVICE_URI,
                    *([THREADS_URI] if THREADS_URI in workload_reader_namespaces else []),
                    LLM_INGRESS_URI,
                    *([CENTRAL_SAMPLER_URI] if env.central_sampler is not None else []),
                    MCP_EDGE_URI,
                    ENVIRONMENT_CONTROLLER_URI,
                }
            ),
            # The app uses the ordinary grant and Identity RPCs. PolicyService
            # authorizes policy declarations separately for the Crossplane provider's SVID.
            writer_services=sorted({APP_URI, *provider, *action_writer}),
            policy_manager_services=sorted({*policy_manager_services, *action_writer}),
            # Each owner claims the Identities its objects name; the Dispatcher uses the gateway Sessions SVID.
            claim_owner_kinds={
                ENVIRONMENT_CONTROLLER_URI: config_pb2.CLAIM_OWNER_KIND_ENVIRONMENT,
                SESSIONS_URI: config_pb2.CLAIM_OWNER_KIND_SESSION,
                MCP_EDGE_URI: config_pb2.CLAIM_OWNER_KIND_CONNECTION,
            },
            database_max_connections=_DATABASE_CONNECTIONS,
            binding_sweep_interval=_BINDING_SWEEP_INTERVAL,
            watch_write_timeout=duration_pb2.Duration(seconds=5),
            # MCP Edge and the Sampler call PolicyService as the agent; the Action Service may call as the requesting
            # Identity.
            service_delegation=delegation_pb2.ServiceDelegation(
                direct_tools=True, actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),)
            )
            if offered
            else None,
        )
        self.crossplane_provider_agentplane = crossplane_provider_agentplane
        settings_file = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name="policy-controller-settings", namespace=namespace),
            content=yaml_config(settings),
            path="/etc/agentplane-policy-controller/config.yaml",
        )
        workload = add_service_workload(
            self,
            env,
            serves=[endpoint, grpc_tls_service],
            container="policy-controller",
            image=f"{_IMAGE}:unset",
            extra_ports=[Port(name="health", number=_HEALTH_PORT).container_port()],
            env_variables={DATABASE_URL_ENV: database_url},
            startup=http_probe(
                "/healthz",
                port=_HEALTH_PORT,
                initial_delay_seconds=0,
                period_seconds=_STARTUP_PERIOD_SECONDS,
                failure_threshold=_STARTUP_FAILURE_THRESHOLD,
            ),
            readiness=http_probe("/readyz", port=_HEALTH_PORT, initial_delay_seconds=3),
            liveness=http_probe("/healthz", port=_HEALTH_PORT, initial_delay_seconds=10, period_seconds=30),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(10)),
                memory=MemoryResources(request=memory_request, limit=memory_limit),
            ),
            placement=placement,
            telemetry_enabled=True,
            registry_secret_name=registry_secret_name,
            go_memory_limit=True,
        )
        workload_tls.service_certificate(self, env, container=workload.container, name=NAME, uri=POLICY_CONTROLLER_URI)
        settings_file.mount_into(workload.container, env=CONFIG_FILE_ENV)
        self.account = workload.account

    def add_platform_resources(self) -> None:
        """Add fleet network policy, metrics scraping and expiry alerts."""
        namespace = self.env.namespace
        endpoint = metrics(namespace)
        NetworkPolicy(
            self,
            "network-policy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=endpoint.pods.selector,
            ingress=[
                cilium.SCRAPERS.admit(endpoint.pod_port),
                Pods(namespace=namespace, labels=()).admit(tls_service(namespace).pod_port),
                *(
                    []
                    if self.crossplane_provider_agentplane is None
                    else [self.crossplane_provider_agentplane.admit(tls_service(namespace).pod_port)]
                ),
            ],
            egress=[
                cilium.dns_egress(),
                EgressRule.to_entities(Entity.KUBE_APISERVER),
                database.egress(self.env),
                environment_service.peer(namespace).egress(),
            ],
        )
        ServiceMonitor(
            self,
            "service-monitor",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=endpoint.service_monitor_spec(),
        )
        expiry = f'{_BINDING_EXPIRY_METRIC}{{namespace="{namespace}"}}'
        PrometheusRule(
            self,
            "prometheus-rule",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=PrometheusRuleSpec(
                groups=[
                    group(
                        NAME,
                        [
                            Rule.alert(
                                "AgentplanePolicyBindingExpiryOverdue",
                                f"max({expiry}) > {_OVERDUE_SECONDS}",
                                labels={"severity": "warning", "namespace": namespace},
                                summary="An Agentplane PolicyBinding is overdue for deletion",
                                description=(
                                    "A binding remains in PostgreSQL more than five minutes after its deadline. "
                                    "Check Policy Controller reconciliation and any derived Kubernetes grants."
                                ),
                            ),
                            Rule.alert(
                                "AgentplanePolicyBindingExpiryUnobserved",
                                f"absent_over_time({expiry}[5m])",
                                labels={"severity": "warning", "namespace": namespace},
                                summary="Agentplane PolicyBinding expiry is unobserved",
                                description=(
                                    "No Policy Controller replica reported binding expiry from PostgreSQL "
                                    "in five minutes. Check the deployment, scrapes and database connectivity."
                                ),
                            ),
                        ],
                    )
                ]
            ),
        )
